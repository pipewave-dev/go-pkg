package repository

import (
	"context"
	"time"

	"github.com/pipewave-dev/go-pkg/core/domain/entities"
	"github.com/pipewave-dev/go-pkg/shared/aerror"
)

// DeviceStore maps users to their FCM registration tokens.
//
// FCM has no "send to user" target — only token/topic/condition — so this
// mapping is the application's responsibility by design. Google documents it:
// "An important role for the server is to keep track of each client's
// registered token and keep an updated list of active tokens."
//
// The store deliberately knows nothing about FCM itself; it stores opaque
// token strings so a future APNs/WebPush sender needs no schema change.
type DeviceStore interface {
	// Upsert registers a token, overwriting UserID and Platform if the token
	// already exists, and refreshing LastSeenAt. Overwriting UserID is required
	// for correctness — see entities.Device.
	//
	// device.CreatedAt and device.LastSeenAt are ignored: both are stamped by
	// the server, with CreatedAt preserved from the first registration. Only
	// Token, UserID and Platform are read from the argument.
	Upsert(ctx context.Context, device entities.Device) aerror.AError

	// GetByUser returns every device registered to a user. Returns an empty
	// slice (not RecordNotFound) when the user has none.
	GetByUser(ctx context.Context, userID string) ([]entities.Device, aerror.AError)

	// Delete removes a single token. Deleting a token that does not exist is
	// not an error — reaping races with unregistration.
	Delete(ctx context.Context, token string) aerror.AError

	// DeleteStale removes devices whose LastSeenAt is older than before, and
	// returns how many rows were removed.
	DeleteStale(ctx context.Context, before time.Time) (int, aerror.AError)
}
