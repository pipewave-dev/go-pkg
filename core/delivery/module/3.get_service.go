package moduledelivery

import (
	"context"
	"log/slog"
	"time"

	"github.com/pipewave-dev/go-pkg/core/delivery"
	"github.com/pipewave-dev/go-pkg/core/domain/entities"
	"github.com/pipewave-dev/go-pkg/core/repository"
	business "github.com/pipewave-dev/go-pkg/core/service/business"
	wsSv "github.com/pipewave-dev/go-pkg/core/service/websocket"
	configprovider "github.com/pipewave-dev/go-pkg/provider/config-provider"
	"github.com/pipewave-dev/go-pkg/shared/aerror"
)

func (d *moduleDelivery) Services() delivery.ExportedServices {
	return &getServices{
		wsService:    d.wsService,
		wsOnNewReg:   d.wsOnNewReg,
		wsOnCloseReg: d.wsOnCloseReg,
		repo:         d.repo,
		c:            d.c,
	}
}

func (d *moduleDelivery) Monitoring() business.Monitoring {
	return d.monitoringSvc
}

type getServices struct {
	wsService    wsSv.WsService
	wsOnNewReg   wsSv.OnNewStuffFn
	wsOnCloseReg wsSv.OnCloseStuffFn

	repo repository.AllRepository

	// c is the ConfigStore, needed by CleanUp to read PUSH.STALE_AFTER. It may
	// be nil in tests that construct getServices directly, so every read goes
	// through staleAfter().
	c configprovider.ConfigStore
}

// staleAfter returns the configured PUSH.STALE_AFTER and whether the device
// sweep should run at all.
//
// It reports ok=false whenever the value cannot be trusted (no ConfigStore, no
// PUSH block, or an unset/negative duration). Callers MUST NOT fall back to a
// default: a zero StaleAfter would make the cutoff time.Now(), and since every
// row's last_seen_at is in the past, the sweep would delete EVERY device row.
func (g *getServices) staleAfter() (time.Duration, bool) {
	if g.c == nil {
		return 0, false
	}
	env := g.c.Env()
	if env == nil || env.Push == nil {
		return 0, false
	}
	if env.Push.StaleAfter <= 0 {
		return 0, false
	}
	return env.Push.StaleAfter, true
}

func (g *getServices) CheckOnline(ctx context.Context, userID string) (isOnline bool, aErr aerror.AError) {
	return g.wsService.CheckOnline(ctx, userID)
}

func (g *getServices) OnNewRegister() wsSv.OnNewStuffFn {
	return g.wsOnNewReg
}

func (g *getServices) OnCloseRegister() wsSv.OnCloseStuffFn {
	return g.wsOnCloseReg
}

func (g *getServices) SendToSession(ctx context.Context, userID string, instanceID string, msgType string, payload []byte) aerror.AError {
	return g.wsService.SendToSession(ctx, userID, instanceID, msgType, payload)
}

func (g *getServices) SendToUser(ctx context.Context, userID string, msgType string, payload []byte, opts ...wsSv.SendOpt) aerror.AError {
	return g.wsService.SendToUser(ctx, userID, msgType, payload, opts...)
}

// validDevicePlatforms mirrors the enum documented on entities.Device.Platform.
var validDevicePlatforms = map[string]bool{
	"web":     true,
	"ios":     true,
	"android": true,
}

func (g *getServices) RegisterDevice(ctx context.Context, userID string, token string, platform string) aerror.AError {
	if userID == "" {
		return aerror.New(ctx, aerror.ErrValidateRequired, nil)
	}
	if token == "" {
		return aerror.New(ctx, aerror.ErrValidateRequired, nil)
	}
	if !validDevicePlatforms[platform] {
		return aerror.New(ctx, aerror.ErrValidateOneOf, nil)
	}

	return g.repo.Device().Upsert(ctx, entities.Device{
		Token:    token,
		UserID:   userID,
		Platform: platform,
	})
}

func (g *getServices) UnregisterDevice(ctx context.Context, userID string, token string) aerror.AError {
	if userID == "" {
		return aerror.New(ctx, aerror.ErrValidateRequired, nil)
	}
	if token == "" {
		return aerror.New(ctx, aerror.ErrValidateRequired, nil)
	}
	return g.repo.Device().Delete(ctx, userID, token)
}

func (g *getServices) SendToAnonymous(ctx context.Context, msgType string, payload []byte, isSendAll bool, instanceID []string) aerror.AError {
	return g.wsService.SendToAnonymous(ctx, msgType, payload, isSendAll, instanceID)
}

func (g *getServices) SendToAuthenticated(ctx context.Context, msgType string, payload []byte) aerror.AError {
	return g.wsService.SendToAuthenticated(ctx, msgType, payload)
}

func (g *getServices) SendToAll(ctx context.Context, msgType string, payload []byte) aerror.AError {
	return g.wsService.SendToAll(ctx, msgType, payload)
}

func (g *getServices) DisconnectSession(ctx context.Context, userID string, instanceID string) aerror.AError {
	return g.wsService.DisconnectSession(ctx, userID, instanceID)
}

func (g *getServices) DisconnectUser(ctx context.Context, userID string) aerror.AError {
	return g.wsService.DisconnectUser(ctx, userID)
}

func (g *getServices) SendToUsers(ctx context.Context, userIDs []string, msgType string, payload []byte) aerror.AError {
	return g.wsService.SendToUsers(ctx, userIDs, msgType, payload)
}

func (g *getServices) CheckOnlineMultiple(ctx context.Context, userIDs []string) (map[string]bool, aerror.AError) {
	return g.wsService.CheckOnlineMultiple(ctx, userIDs)
}

func (g *getServices) GetUserSessions(ctx context.Context, userID string) ([]delivery.SessionInfo, aerror.AError) {
	return g.wsService.GetUserSessions(ctx, userID)
}

func (g *getServices) SendToSessionWithAck(ctx context.Context, userID string, instanceID string, msgType string, payload []byte, timeout time.Duration) (acked bool, aErr aerror.AError) {
	return g.wsService.SendToSessionWithAck(ctx, userID, instanceID, msgType, payload, timeout)
}

func (g *getServices) SendToUserWithAck(ctx context.Context, userID string, msgType string, payload []byte, timeout time.Duration) (acked bool, aErr aerror.AError) {
	return g.wsService.SendToUserWithAck(ctx, userID, msgType, payload, timeout)
}

func (g *getServices) CleanUp(ctx context.Context) aerror.AError {
	var multiErr aerror.AMultiError

	err1 := g.repo.ActiveConnStore().CleanUpExpiredConnections(ctx)
	err2 := g.repo.PendingMessage().CleanUpExpiredPendingMessages(ctx)

	// Device sweep: reap registrations not seen for PUSH.STALE_AFTER. Without
	// this, dead FCM tokens are only dropped opportunistically on a send
	// attempt, so a user who is never messaged is never cleaned up and rows
	// accumulate forever.
	//
	// DANGER: this is skipped entirely when StaleAfter is absent or zero. A
	// zero value would yield a cutoff of time.Now(), which is newer than every
	// row's last_seen_at and would therefore delete the ENTIRE devices table.
	// Never substitute a default here — see staleAfter().
	var err3 aerror.AError
	if staleAfter, ok := g.staleAfter(); ok {
		cutoff := time.Now().Add(-staleAfter)

		deleted, aErr := g.repo.Device().DeleteStale(ctx, cutoff)
		err3 = aErr
		if aErr == nil && deleted > 0 {
			slog.InfoContext(ctx, "Cleaned up stale device registrations",
				slog.Int("deleted", deleted),
				slog.Time("cutoff", cutoff))
		}
	}

	// aerror.Append doesn't filter nil errors, so only append the ones that actually
	// failed — otherwise multiErr would be considered non-nil even on full success.
	if err1 != nil {
		multiErr = aerror.Append(multiErr, err1)
	}
	if err2 != nil {
		multiErr = aerror.Append(multiErr, err2)
	}
	if err3 != nil {
		multiErr = aerror.Append(multiErr, err3)
	}

	if multiErr == nil {
		return nil
	}

	slog.ErrorContext(ctx, "Failed to clean up expired websocket resources",
		slog.Any("activeConnError", err1),
		slog.Any("pendingMessageError", err2),
		slog.Any("staleDeviceError", err3))

	// CleanUp's signature returns a single AError, so the accumulated multi-error is
	// wrapped as its origin rather than discarded.
	return aerror.New(ctx, aerror.ErrUnexpectedBussiness, multiErr)
}
