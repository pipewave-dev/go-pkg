package push

import (
	"context"

	"github.com/pipewave-dev/go-pkg/shared/aerror"
)

// PushOption is the notification content a caller wants delivered when the
// target user has no active connection.
//
// Pipewave's websocket payload is an opaque []byte with a free-form msgType,
// so there is nothing to derive a title/body from — the caller states it
// explicitly or no push is sent.
type PushOption struct {
	Title string
	Body  string
	Data  map[string]string
}

// DeadToken is a token the provider reported as permanently invalid, so the
// caller should remove it from the DeviceStore.
//
// Only permanent failures appear here. A transient failure (rate limit,
// provider outage) is never reported as dead.
type DeadToken struct {
	Token  string
	Reason string
}

// PushSender delivers a notification to raw device tokens.
//
// It deliberately knows nothing about users — resolving a user to their tokens
// is the DeviceStore's job. That split keeps a future APNs or WebPush sender a
// drop-in addition.
type PushSender interface {
	Send(ctx context.Context, tokens []string, p PushOption) ([]DeadToken, aerror.AError)
}
