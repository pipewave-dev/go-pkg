package fcm

import (
	"errors"
	"testing"
)

// TestIsDeadTokenErr_NilIsNotDead guards the success path.
func TestIsDeadTokenErr_NilIsNotDead(t *testing.T) {
	if isDeadTokenErr(nil) {
		t.Fatal("nil error must not be treated as a dead token")
	}
}

// TestIsDeadTokenErr_GenericErrorIsNotDead is the critical guard: anything we
// do not positively recognise as UNREGISTERED must be kept. In particular
// INVALID_ARGUMENT is returned for malformed payloads, and treating it as dead
// would wipe every recipient's token on one bad message.
func TestIsDeadTokenErr_GenericErrorIsNotDead(t *testing.T) {
	if isDeadTokenErr(errors.New("INVALID_ARGUMENT: invalid payload")) {
		t.Fatal("INVALID_ARGUMENT must never be treated as a dead token")
	}
	if isDeadTokenErr(errors.New("QUOTA_EXCEEDED")) {
		t.Fatal("a transient quota error must not be treated as a dead token")
	}
}
