package delivery

import (
	"context"
	"net/http"
	"time"

	business "github.com/pipewave-dev/go-pkg/core/service/business"
	wsSv "github.com/pipewave-dev/go-pkg/core/service/websocket"
	"github.com/pipewave-dev/go-pkg/export/types"
	"github.com/pipewave-dev/go-pkg/shared/aerror"
)

// BroadcastTarget defines the target audience for a broadcast message.
type BroadcastTarget int

const (
	BroadcastAll      BroadcastTarget = iota // All connections (authenticated + anonymous)
	BroadcastAuthOnly                        // Only authenticated users
	BroadcastAnonOnly                        // Only anonymous connections
)

// SessionInfo is an alias for the websocket package SessionInfo type.
type SessionInfo = wsSv.SessionInfo

// ModuleDelivery is the main interface exposed by pipewave. External Go services embed it as a module.
type ModuleDelivery interface {
	SetFns(fns *types.Fns)

	Mux() *http.ServeMux

	// WsMiddlewares wraps h in the client-listener middleware chain
	// (request/trace ID propagation + CORS). Anything mounted onto Mux()
	// alongside the core's "/" catch-all must be wrapped in this, otherwise
	// it silently loses both: a more specific pattern takes precedence over
	// "/", so it never reaches the chain the catch-all applies.
	WsMiddlewares(h http.Handler) http.Handler

	Services() ExportedServices
	Monitoring() business.Monitoring
	IsHealthy() bool
	RunMigration() error
	Shutdown()

	// ServeMetrics starts the metrics listener and blocks. Returns nil
	// immediately when metrics are disabled. Callers should log, not exit,
	// on error — a metrics listener must never take the server down.
	ServeMetrics() error
	// ShutdownMetrics stops the metrics listener.
	ShutdownMetrics(ctx context.Context) error
	// CallbackObserver returns the webhook call observer, or nil when metrics
	// are disabled. Typed as any so core/delivery does not import
	// server/webhook; the container type-asserts it to webhook.CallObserver.
	CallbackObserver() any
}

type ExportedServices interface {
	SendToSession(ctx context.Context, userID string, instanceID string, msgType string, payload []byte) aerror.AError
	SendToUser(ctx context.Context, userID string, msgType string, payload []byte, opts ...wsSv.SendOpt) aerror.AError

	// RegisterDevice records an FCM registration token for a user. Re-registering
	// an existing token moves it to this user.
	RegisterDevice(ctx context.Context, userID string, token string, platform string) aerror.AError

	// UnregisterDevice removes a token owned by userID. Removing an unknown
	// token, or a token owned by a different user, is not an error — it is a
	// no-op success (see repository.DeviceStore.Delete for why).
	UnregisterDevice(ctx context.Context, userID string, token string) aerror.AError

	OnNewRegister() wsSv.OnNewStuffFn
	OnCloseRegister() wsSv.OnCloseStuffFn

	DisconnectSession(ctx context.Context, userID string, instanceID string) aerror.AError

	// DisconnectUser force disconnects all sessions of a user.
	DisconnectUser(ctx context.Context, userID string) aerror.AError

	// SendToUsers broadcasts to multiple users in a single publish.
	SendToUsers(ctx context.Context, userIDs []string, msgType string, payload []byte) aerror.AError

	CheckOnline(ctx context.Context, userID string) (isOnline bool, aErr aerror.AError)
	// CheckOnlineMultiple checks online status of multiple users at once.
	CheckOnlineMultiple(ctx context.Context, userIDs []string) (map[string]bool, aerror.AError)

	// GetUserSessions returns detailed session info for a user.
	GetUserSessions(ctx context.Context, userID string) ([]SessionInfo, aerror.AError)

	// SendToSessionWithAck sends to a specific session and waits for client acknowledgment.
	SendToSessionWithAck(ctx context.Context, userID string, instanceID string, msgType string, payload []byte, timeout time.Duration) (acked bool, aErr aerror.AError)

	// SendToUserWithAck sends to a user and waits for client acknowledgment. (experimental, may be removed in the future)
	SendToUserWithAck(ctx context.Context, userID string, msgType string, payload []byte, timeout time.Duration) (acked bool, aErr aerror.AError)

	SendToAll(ctx context.Context, msgType string, payload []byte) aerror.AError

	SendToAnonymous(ctx context.Context, msgType string, payload []byte, isSendAll bool, instanceID []string) aerror.AError

	SendToAuthenticated(ctx context.Context, msgType string, payload []byte) aerror.AError

	CleanUp(ctx context.Context) aerror.AError
}
