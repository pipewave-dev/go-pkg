package msghub

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	repo "github.com/pipewave-dev/go-pkg/core/repository"
	workerpool "github.com/pipewave-dev/go-pkg/pkg/worker-pool"
	configprovider "github.com/pipewave-dev/go-pkg/provider/config-provider"
	fncollector "github.com/pipewave-dev/go-pkg/provider/fn-collector"
	"github.com/samber/do/v2"
)

func NewDI(i do.Injector) (MessageHubSvc, error) {
	c := do.MustInvoke[configprovider.ConfigStore](i)
	allRepo := do.MustInvoke[repo.AllRepository](i)
	cleanupTask := do.MustInvoke[fncollector.CleanupTask](i)
	wp := do.MustInvoke[*workerpool.WorkerPool](i)

	cfg := c.Env().ActiveConnection
	ins := &msgHubSvc{
		registry: make(map[string]map[string]entry),
		repo:     allRepo.PendingMessage(),
		ttl:      cfg.HeartbeatCutoff + time.Minute, // ensure pending messages live at least until the next expected heartbeat
		wp:       wp,
	}

	cleanupTask.RegTask(ins.Shutdown, fncollector.FnPriorityNormal)
	return ins, nil
}

type entry struct {
	timer *time.Timer
	gen   uint64
}

const shutdownReconnectGracePeriod = 1 * time.Second

type msgHubSvc struct {
	mu       sync.RWMutex
	registry map[string]map[string]entry // userID -> instanceID -> entry
	repo     repo.PendingMessageRepo
	ttl      time.Duration
	genSeq   atomic.Uint64

	wp *workerpool.WorkerPool
}

func (s *msgHubSvc) Register(userID, instanceID string, onExpired func()) {
	s.registerWithTTL(userID, instanceID, s.ttl, onExpired)
}

// registerWithTTL waits on a runtime timer, never on a pooled worker: the pool also
// handles inbound messages, so parking one worker per disconnected session for the
// whole TTL would stall the server after only `WORKERS` disconnects.
func (s *msgHubSvc) registerWithTTL(userID, instanceID string, ttl time.Duration, onExpired func()) {
	gen := s.genSeq.Add(1)

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.registry[userID] == nil {
		s.registry[userID] = make(map[string]entry)
	}
	if prev, ok := s.registry[userID][instanceID]; ok {
		prev.timer.Stop() // cancel any stale registration
	}
	s.registry[userID][instanceID] = entry{
		gen:   gen,
		timer: time.AfterFunc(ttl, func() { s.expire(userID, instanceID, gen, onExpired) }),
	}
}

// expire runs onExpired only if the registration that started the timer is still the
// current one; a session that was deregistered or registered again is left alone.
func (s *msgHubSvc) expire(userID, instanceID string, gen uint64, onExpired func()) {
	s.mu.Lock()
	m := s.registry[userID]
	if e, ok := m[instanceID]; !ok || e.gen != gen {
		s.mu.Unlock()
		return
	}
	delete(m, instanceID)
	if len(m) == 0 {
		delete(s.registry, userID)
	}
	s.mu.Unlock()

	// The pool bounds concurrent storage work when many sessions expire together. If its
	// queue is full, run here instead: this goroutine belongs to the timer, and dropping
	// the task would leak the session record.
	if !s.wp.Submit(onExpired) {
		onExpired()
	}
}

func (s *msgHubSvc) Deregister(userID, instanceID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m, ok := s.registry[userID]; ok {
		if e, ok2 := m[instanceID]; ok2 {
			e.timer.Stop()
			delete(m, instanceID)
		}
		if len(m) == 0 {
			delete(s.registry, userID)
		}
	}
}

func (s *msgHubSvc) IsRegistered(userID, instanceID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if m, ok := s.registry[userID]; ok {
		_, ok2 := m[instanceID]
		return ok2
	}
	return false
}

func (s *msgHubSvc) GetSessions(userID string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	m, ok := s.registry[userID]
	if !ok {
		return nil
	}
	sessions := make([]string, 0, len(m))
	for instanceID := range m {
		sessions = append(sessions, instanceID)
	}
	return sessions
}

func (s *msgHubSvc) Save(ctx context.Context, userID, instanceID string, wrappedMsg []byte) error {
	// sendAt uses wall-clock time for ordering within the repo; this is intentional.
	aErr := s.repo.Create(ctx, userID, instanceID, time.Now(), wrappedMsg)
	if aErr != nil {
		slog.ErrorContext(ctx, "MessageHubSvc.Save: failed",
			slog.String("userID", userID),
			slog.String("instanceID", instanceID),
			slog.Any("error", aErr))
		return aErr
	}
	return nil
}

func (s *msgHubSvc) Consume(ctx context.Context, userID, instanceID string) ([][]byte, error) {
	msgs, maxSendAt, aErr := s.repo.GetAll(ctx, userID, instanceID)
	if aErr != nil {
		slog.ErrorContext(ctx, "MessageHubSvc.Consume: GetAll failed",
			slog.String("userID", userID),
			slog.String("instanceID", instanceID),
			slog.Any("error", aErr))
		return nil, aErr
	}
	if len(msgs) == 0 {
		return nil, nil
	}

	// DeleteUpTo, not DeleteAll: a message Saved for this session between the GetAll
	// read above and this delete (e.g. another container's SendToSession racing this
	// reconnect) has a SendAt greater than maxSendAt, so it survives instead of being
	// silently dropped.
	if delErr := s.repo.DeleteUpTo(ctx, userID, instanceID, maxSendAt); delErr != nil {
		slog.ErrorContext(ctx, "MessageHubSvc.Consume: DeleteUpTo failed — messages may re-deliver on next reconnect",
			slog.String("userID", userID),
			slog.String("instanceID", instanceID),
			slog.Any("error", delErr))
	}

	return msgs, nil
}

func (s *msgHubSvc) DeleteAllPendingMessage(ctx context.Context, userID, instanceID string) {
	if delErr := s.repo.DeleteAll(ctx, userID, instanceID); delErr != nil {
		slog.ErrorContext(ctx, "MessageHubSvc.DeleteAllPendingMessage: DeleteAll failed — messages may re-deliver on next reconnect",
			slog.String("userID", userID),
			slog.String("instanceID", instanceID),
			slog.Any("error", delErr))
	}
}

func (s *msgHubSvc) Shutdown() {
	time.Sleep(shutdownReconnectGracePeriod)

	type canceledSession struct {
		userID     string
		instanceID string
		timer      *time.Timer
	}

	s.mu.Lock()
	sessions := make([]canceledSession, 0)
	for userID, instances := range s.registry {
		for instanceID, e := range instances {
			sessions = append(sessions, canceledSession{
				userID:     userID,
				instanceID: instanceID,
				timer:      e.timer,
			})
		}
	}
	s.registry = make(map[string]map[string]entry)
	s.mu.Unlock()

	for _, session := range sessions {
		session.timer.Stop()
	}

	if len(sessions) == 0 {
		return
	}

	attrs := make([]any, 0, len(sessions)*2+1)
	attrs = append(attrs, slog.Int("cancelledTimers", len(sessions)))
	for _, session := range sessions {
		attrs = append(attrs,
			slog.String("userID", session.userID),
			slog.String("instanceID", session.instanceID),
		)
	}
	slog.Warn("MessageHubSvc.Shutdown: cancelled active temp-disconnect timers before expiry; pending messages remain until reconnect or separate cleanup", attrs...)
}
