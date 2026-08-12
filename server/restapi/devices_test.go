package restapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pipewave-dev/go-pkg/shared/aerror"
)

type fakeDeviceSvc struct {
	registeredUserID string
	registeredToken  string
	unregisteredTok  string
}

func (f *fakeDeviceSvc) RegisterDevice(ctx context.Context, userID, token, platform string) aerror.AError {
	f.registeredUserID = userID
	f.registeredToken = token
	return nil
}

func (f *fakeDeviceSvc) UnregisterDevice(ctx context.Context, token string) aerror.AError {
	f.unregisteredTok = token
	return nil
}

func okInspect(ctx context.Context, token string, h http.Header) (string, bool, map[string]string, error) {
	return "alice", false, nil, nil
}

// TestRegister_NoAuth_401 proves the endpoint is not open.
func TestRegister_NoAuth_401(t *testing.T) {
	h := &deviceHandlers{svc: nil, inspect: okInspect}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/devices",
		strings.NewReader(`{"fcm_token":"t","platform":"web"}`))

	h.register(w, r)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without Authorization, got %d", w.Code)
	}
}

// TestRegister_UserIDComesFromToken_NotBody is the security assertion: a
// caller cannot register a device against someone else's user id by
// supplying it in the request body.
func TestRegister_UserIDComesFromToken_NotBody(t *testing.T) {
	svc := &fakeDeviceSvc{}
	h := &deviceHandlers{svc: svc, inspect: okInspect}
	w := httptest.NewRecorder()
	// Body claims to be "mallory"; the inspected token says "alice".
	r := httptest.NewRequest(http.MethodPost, "/api/v1/devices",
		strings.NewReader(`{"fcm_token":"tok-1","platform":"web","user_id":"mallory"}`))
	r.Header.Set("Authorization", "Bearer alice-token")

	h.register(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if svc.registeredUserID != "alice" {
		t.Fatalf("user id must come from the inspected token, got %q", svc.registeredUserID)
	}
}

func TestRegister_MissingToken_400(t *testing.T) {
	h := &deviceHandlers{svc: &fakeDeviceSvc{}, inspect: okInspect}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/devices",
		strings.NewReader(`{"platform":"web"}`))
	r.Header.Set("Authorization", "Bearer alice-token")

	h.register(w, r)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 without fcm_token, got %d", w.Code)
	}
}

func TestRegister_BadPlatform_400(t *testing.T) {
	h := &deviceHandlers{svc: &fakeDeviceSvc{}, inspect: okInspect}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/devices",
		strings.NewReader(`{"fcm_token":"t","platform":"toaster"}`))
	r.Header.Set("Authorization", "Bearer alice-token")

	h.register(w, r)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown platform, got %d", w.Code)
	}
}

// TestRegister_AnonymousRejected: an anonymous session has no stable user to
// attach a device to. This exercises the case where an anonymous session
// still returns a non-empty user id — checking isAnonymous explicitly (not
// just an empty uid) is required to reject it.
func TestRegister_AnonymousRejected(t *testing.T) {
	anonInspect := func(ctx context.Context, token string, hd http.Header) (string, bool, map[string]string, error) {
		return "some-anon-id", true, nil, nil
	}
	h := &deviceHandlers{svc: &fakeDeviceSvc{}, inspect: anonInspect}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/devices",
		strings.NewReader(`{"fcm_token":"t","platform":"web"}`))
	r.Header.Set("Authorization", "Bearer anon")

	h.register(w, r)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for anonymous session, got %d", w.Code)
	}
}
