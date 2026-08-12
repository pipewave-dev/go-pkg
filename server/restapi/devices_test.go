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
	registeredCalled bool

	unregisterUserID string
	unregisterToken  string
	unregisterCalled bool
}

func (f *fakeDeviceSvc) RegisterDevice(ctx context.Context, userID, token, platform string) aerror.AError {
	f.registeredCalled = true
	f.registeredUserID = userID
	f.registeredToken = token
	return nil
}

func (f *fakeDeviceSvc) UnregisterDevice(ctx context.Context, userID, token string) aerror.AError {
	f.unregisterCalled = true
	f.unregisterUserID = userID
	f.unregisterToken = token
	return nil
}

func okInspect(ctx context.Context, token string, h http.Header) (string, bool, map[string]string, error) {
	return "alice", false, nil, nil
}

// TestNewDeviceMux_NilInspect_Panics is the constructor guard: this endpoint
// is unauthenticated and internet-facing, so a misconfigured deployment (nil
// InspectToken) must fail loudly at wire-up rather than nil-panic on the
// first live POST.
func TestNewDeviceMux_NilInspect_Panics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("expected NewDeviceMux to panic with a nil InspectToken")
		}
	}()
	NewDeviceMux(nil, nil)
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
// caller cannot register a device against someone else's user id. There is
// no user_id field on registerDeviceReq at all, so RegisterDevice is only
// ever called with the userID authenticate() resolved from the inspected
// token — this asserts both the userID and the token/platform actually sent
// arrive unmodified at the service layer.
func TestRegister_UserIDComesFromToken_NotBody(t *testing.T) {
	svc := &fakeDeviceSvc{}
	h := &deviceHandlers{svc: svc, inspect: okInspect}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/devices",
		strings.NewReader(`{"fcm_token":"tok-1","platform":"web"}`))
	r.Header.Set("Authorization", "Bearer alice-token")

	h.register(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if !svc.registeredCalled {
		t.Fatal("expected RegisterDevice to be called")
	}
	if svc.registeredUserID != "alice" {
		t.Fatalf("user id must come from the inspected token, got %q", svc.registeredUserID)
	}
	if svc.registeredToken != "tok-1" {
		t.Fatalf("fcm token must be passed through unmodified, got %q", svc.registeredToken)
	}
}

// TestRegister_UnknownUserIDField_Rejected proves a caller cannot even
// smuggle a user_id into the body: registerDeviceReq has no such field, and
// decodeBody (respond.go) rejects unknown fields outright, so the attempt
// never reaches the handler logic at all.
func TestRegister_UnknownUserIDField_Rejected(t *testing.T) {
	svc := &fakeDeviceSvc{}
	h := &deviceHandlers{svc: svc, inspect: okInspect}
	w := httptest.NewRecorder()
	// Body claims to be "mallory"; the inspected token says "alice".
	r := httptest.NewRequest(http.MethodPost, "/api/v1/devices",
		strings.NewReader(`{"fcm_token":"tok-1","platform":"web","user_id":"mallory"}`))
	r.Header.Set("Authorization", "Bearer alice-token")

	h.register(w, r)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown user_id field, got %d", w.Code)
	}
	if svc.registeredCalled {
		t.Fatal("RegisterDevice must not be called when the body fails to decode")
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

// TestUnregister_NoAuth_401 proves DELETE is not open either.
func TestUnregister_NoAuth_401(t *testing.T) {
	svc := &fakeDeviceSvc{}
	h := &deviceHandlers{svc: svc, inspect: okInspect}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodDelete, "/api/v1/devices/bobs-secret-fcm-token", nil)

	h.unregister(w, r)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without Authorization, got %d", w.Code)
	}
	if svc.unregisterCalled {
		t.Fatal("UnregisterDevice must not be called without authentication")
	}
}

// TestUnregister_OwnToken_Succeeds: a user can delete their own device.
func TestUnregister_OwnToken_Succeeds(t *testing.T) {
	svc := &fakeDeviceSvc{}
	h := &deviceHandlers{svc: svc, inspect: okInspect}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodDelete, "/api/v1/devices/alices-token", nil)
	r.SetPathValue("token", "alices-token")
	r.Header.Set("Authorization", "Bearer alice-token")

	h.unregister(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if !svc.unregisterCalled {
		t.Fatal("expected UnregisterDevice to be called")
	}
	if svc.unregisterUserID != "alice" {
		t.Fatalf("expected userID alice, got %q", svc.unregisterUserID)
	}
	if svc.unregisterToken != "alices-token" {
		t.Fatalf("expected token alices-token, got %q", svc.unregisterToken)
	}
}

// TestUnregister_OtherUsersToken_ScopedByUserID is the ownership security
// assertion the earlier review found missing: alice authenticates with her
// own token but names bob's device in the path. The handler must still pass
// alice's userID (never bob's, never none) down to UnregisterDevice — it is
// the service/repository layer's user_id predicate that then makes this a
// no-op against bob's row, but the HTTP layer's job is to never let the
// caller assert an identity other than their own. This test asserts the
// exact userID handed to the fake store, not merely the HTTP status code.
func TestUnregister_OtherUsersToken_ScopedByUserID(t *testing.T) {
	svc := &fakeDeviceSvc{}
	h := &deviceHandlers{svc: svc, inspect: okInspect} // authenticates as "alice"
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodDelete, "/api/v1/devices/bobs-secret-fcm-token", nil)
	r.SetPathValue("token", "bobs-secret-fcm-token")
	r.Header.Set("Authorization", "Bearer alice-token")

	h.unregister(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 (no-op success, not an error), got %d", w.Code)
	}
	if !svc.unregisterCalled {
		t.Fatal("expected UnregisterDevice to be called")
	}
	if svc.unregisterUserID != "alice" {
		t.Fatalf("userID passed to the store must be the authenticated caller (alice), got %q — "+
			"this is the check that stops alice from deleting bob's device", svc.unregisterUserID)
	}
	if svc.unregisterToken != "bobs-secret-fcm-token" {
		t.Fatalf("expected token bobs-secret-fcm-token, got %q", svc.unregisterToken)
	}
}

// TestUnregister_Anonymous_401 mirrors the register-path anonymous check.
func TestUnregister_Anonymous_401(t *testing.T) {
	anonInspect := func(ctx context.Context, token string, hd http.Header) (string, bool, map[string]string, error) {
		return "some-anon-id", true, nil, nil
	}
	svc := &fakeDeviceSvc{}
	h := &deviceHandlers{svc: svc, inspect: anonInspect}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodDelete, "/api/v1/devices/tok", nil)
	r.SetPathValue("token", "tok")
	r.Header.Set("Authorization", "Bearer anon")

	h.unregister(w, r)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for anonymous session, got %d", w.Code)
	}
	if svc.unregisterCalled {
		t.Fatal("UnregisterDevice must not be called for an anonymous session")
	}
}

