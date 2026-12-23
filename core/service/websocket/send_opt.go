package websocket

import (
	"github.com/pipewave-dev/go-pkg/core/service/push"
)

// SendOpts is the resolved set of options for a send call.
type SendOpts struct {
	// Push, when non-nil, asks for a push notification if the target user has
	// no active connection. Nil means never push — that is the default, so
	// existing callers keep their exact current behaviour.
	Push *push.PushOption
}

// SendOpt mutates SendOpts. Exposed as a variadic argument so adding options
// never breaks existing call sites.
type SendOpt func(*SendOpts)

// WithPush enables push fallback for this send.
//
// The push fires when the user has no active connection. Pipewave cannot
// distinguish "closed the app" from "briefly lost signal", so a user who is
// mid-reconnect may receive both the websocket message and a push. That
// trade-off is deliberate: a duplicate notification is preferable to a missed one.
func WithPush(p push.PushOption) SendOpt {
	return func(o *SendOpts) {
		o.Push = &p
	}
}

// ResolveSendOpts folds variadic options into a single struct.
func ResolveSendOpts(opts ...SendOpt) SendOpts {
	var resolved SendOpts
	for _, opt := range opts {
		if opt != nil {
			opt(&resolved)
		}
	}
	return resolved
}
