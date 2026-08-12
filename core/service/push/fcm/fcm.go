package fcm

import (
	"context"
	"log/slog"

	firebase "firebase.google.com/go/v4"
	"firebase.google.com/go/v4/messaging"
	"google.golang.org/api/option"

	"github.com/pipewave-dev/go-pkg/core/service/push"
	"github.com/pipewave-dev/go-pkg/shared/aerror"
)

// maxTokensPerCall is the FCM limit for SendEach.
//
// Note SendEach issues one HTTP request per token internally — the old batch
// endpoint behind SendAll/SendMulticast was discontinued by Google and those
// methods were removed from the SDK. A user with 4 devices costs 4 requests.
const maxTokensPerCall = 500

type fcmSender struct {
	client *messaging.Client
}

// init registers this implementation with push.NewDI, so that importing this
// package is what makes PUSH.PROVIDER=fcm resolvable. The dependency only
// points fcm → push (never back), which is what keeps push free of a
// Firebase dependency for deployments that do not use it.
func init() {
	push.RegisterBuilder("fcm", func(ctx context.Context, cfg push.BuilderConfig) (push.PushSender, error) {
		return New(ctx, cfg.ServiceAccountJSON)
	})
}

// New builds an FCM-backed PushSender from a service account key file.
func New(ctx context.Context, serviceAccountJSONPath string) (push.PushSender, error) {
	app, err := firebase.NewApp(ctx, nil, option.WithCredentialsFile(serviceAccountJSONPath))
	if err != nil {
		return nil, err
	}
	client, err := app.Messaging(ctx)
	if err != nil {
		return nil, err
	}
	return &fcmSender{client: client}, nil
}

func (s *fcmSender) Send(ctx context.Context, tokens []string, p push.PushOption) ([]push.DeadToken, aerror.AError) {
	if len(tokens) == 0 {
		return nil, nil
	}

	dead := make([]push.DeadToken, 0)
	for start := 0; start < len(tokens); start += maxTokensPerCall {
		end := start + maxTokensPerCall
		if end > len(tokens) {
			end = len(tokens)
		}
		chunk := tokens[start:end]

		msgs := make([]*messaging.Message, 0, len(chunk))
		for _, tok := range chunk {
			msgs = append(msgs, &messaging.Message{
				Token: tok,
				Notification: &messaging.Notification{
					Title: p.Title,
					Body:  p.Body,
				},
				Data: p.Data,
			})
		}

		resp, err := s.client.SendEach(ctx, msgs)
		if err != nil {
			// Whole-call failure (network, auth). Nothing is known to be dead.
			return dead, aerror.New(ctx, aerror.ErrOrigin, err)
		}

		for i, r := range resp.Responses {
			if r.Success {
				continue
			}
			if isDeadTokenErr(r.Error) {
				dead = append(dead, push.DeadToken{
					Token:  chunk[i],
					Reason: r.Error.Error(),
				})
				continue
			}
			slog.WarnContext(ctx, "fcm: transient send failure, keeping token",
				slog.String("error", r.Error.Error()))
		}
	}

	return dead, nil
}

// isDeadTokenErr reports whether an error means the token will never be valid
// again.
//
// INVALID_ARGUMENT is deliberately NOT treated as dead: FCM also returns it for
// a malformed payload, so treating it as a dead token would delete every
// recipient's token on a single bad message. Anything not positively
// identified as UNREGISTERED is treated as transient and the token is kept.
func isDeadTokenErr(err error) bool {
	if err == nil {
		return false
	}
	return messaging.IsUnregistered(err)
}
