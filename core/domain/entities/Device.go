package entities

import (
	"time"
)

// Device is one FCM registration token owned by a user.
//
// Keyed by Token (globally unique, issued by Google) rather than by
// (UserID, InstanceID): a browser's FCM token survives page reloads while
// InstanceID is regenerated on every load, so keying by InstanceID would
// create one row per reload and deliver duplicate notifications.
//
// Keying by token also makes logout/login on a shared browser correct: the
// same token gets re-Upserted with the new UserID, so it changes owner
// instead of leaving a stale row that would leak notifications to the
// previous user.
type Device struct {
	// Token is the FCM registration token. Primary key.
	Token string

	// UserID owns this device. Indexed for fanout.
	UserID string

	// Platform is "web", "ios" or "android".
	Platform string

	CreatedAt time.Time

	// LastSeenAt is refreshed on every re-registration and drives the
	// stale sweep (Google treats a registration inactive for a month as stale).
	LastSeenAt time.Time
}
