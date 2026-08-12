package mediatorsvc

import (
	"context"
	"log/slog"

	wsSv "github.com/pipewave-dev/go-pkg/core/service/websocket"
	br "github.com/pipewave-dev/go-pkg/core/service/websocket/broadcast"
	"github.com/pipewave-dev/go-pkg/shared/aerror"
)

// SendToUser broadcasts across all containers to deliver to the given userID.
//
// The push fallback is resolved and fired here, on the mediator, rather than in
// the node-local broadcast handler: pl below is published over pubsub to every
// container holding a session for this user, so a per-container push would send
// one notification per container. The mediator runs exactly once per call.
func (m *mediatorSvc) SendToUser(ctx context.Context, userID string, msgType string, payload []byte, opts ...wsSv.SendOpt) aerror.AError {
	resolved := wsSv.ResolveSendOpts(opts...)

	pl := br.SendToUserParams{
		UserId:  userID,
		MsgType: msgType,
		Payload: payload,
	}

	localAction := func() {
		m.broadcastHandler.SendToUser(ctx,
			pl)
	}
	targetContainerAction := func(containerIDs []string) {
		err := m.broadcast.SendToUser(ctx, containerIDs, pl).Publish()
		if err != nil {
			slog.ErrorContext(ctx, "Failed to broadcast SendToUser",
				slog.String("userID", userID),
				slog.Any("containerIDs", containerIDs),
				slog.Any("error", err))
		}
	}

	findThenAction := &findUserConn{
		ctx:                   ctx,
		userID:                userID,
		localAction:           localAction,
		targetContainerAction: targetContainerAction,
		c:                     m.c,
		connections:           m.connections,
		activeConnRepo:        m.activeConnRepo,
	}

	aErr := findThenAction.findThenAction()

	// Best-effort, after fanout: never let a push problem fail the send.
	m.maybePush(ctx, userID, resolved.Push)

	return aErr
}
