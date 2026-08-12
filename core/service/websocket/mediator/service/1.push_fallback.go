package mediatorsvc

import (
	"context"
	"log/slog"

	"github.com/pipewave-dev/go-pkg/core/service/push"
)

// maybePush sends a push notification when the user has no active connection.
//
// It runs on the mediator, before the pubsub fanout, on purpose: SendToUserParams
// is delivered to every container holding a session, so pushing from the
// node-local broadcast handler would send one notification per container.
//
// "Offline" here means CountActiveConnections == 0. That deliberately counts a
// user who is briefly reconnecting as offline — distinguishing the two would
// need a cross-node last-connection-close event, which is racy and far more
// complex. Over-notifying is the accepted trade-off.
//
// Push is best-effort: every failure is logged and swallowed so a push problem
// can never break realtime delivery.
func (m *mediatorSvc) maybePush(ctx context.Context, userID string, p *push.PushOption) {
	if p == nil {
		return
	}
	if m.pushSender == nil || m.deviceRepo == nil {
		slog.WarnContext(ctx, "push requested but push is disabled, ignoring",
			slog.String("userID", userID))
		return
	}

	count, aErr := m.activeConnRepo.CountActiveConnections(ctx, userID)
	if aErr != nil {
		slog.ErrorContext(ctx, "push: failed to count active connections, skipping push",
			slog.String("userID", userID), slog.Any("error", aErr))
		return
	}
	if count > 0 {
		return
	}

	devices, aErr := m.deviceRepo.GetByUser(ctx, userID)
	if aErr != nil {
		slog.ErrorContext(ctx, "push: failed to load devices",
			slog.String("userID", userID), slog.Any("error", aErr))
		return
	}
	if len(devices) == 0 {
		return
	}

	tokens := make([]string, 0, len(devices))
	for _, d := range devices {
		tokens = append(tokens, d.Token)
	}

	dead, aErr := m.pushSender.Send(ctx, tokens, *p)
	if aErr != nil {
		slog.ErrorContext(ctx, "push: send failed",
			slog.String("userID", userID), slog.Any("error", aErr))
		// Fall through: dead tokens reported before the failure are still valid.
	}

	m.reapDeadTokens(ctx, userID, dead)
}

// reapDeadTokens removes tokens the provider reported as permanently invalid.
//
// Split out of maybePush so it can be exercised without a live activeConnRepo.
// Like the rest of the push path it is best-effort: a delete failure is logged
// and the remaining tokens are still attempted.
func (m *mediatorSvc) reapDeadTokens(ctx context.Context, userID string, dead []push.DeadToken) {
	if m.deviceRepo == nil {
		return
	}

	for _, d := range dead {
		if delErr := m.deviceRepo.Delete(ctx, userID, d.Token); delErr != nil {
			slog.ErrorContext(ctx, "push: failed to reap dead token",
				slog.String("userID", userID), slog.Any("error", delErr))
			continue
		}
		slog.InfoContext(ctx, "push: reaped dead token",
			slog.String("userID", userID), slog.String("reason", d.Reason))
	}
}
