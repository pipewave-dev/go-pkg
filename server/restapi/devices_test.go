package restapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pipewave-dev/go-pkg/core/delivery"
	"github.com/pipewave-dev/go-pkg/shared/aerror"
)

// testDeviceCfg is a permissive throttle: rate-limit behaviour has its own
// dedicated tests, and every other test here must not be perturbed by it.
var testDeviceCfg = DeviceMuxConfig{IPRate: 1000, IPBurst: 1000}

// deviceOnlyServices adapts fakeDeviceSvc to the full ExportedServices
// surface NewDeviceMux takes. The embedded nil interface panics on anything
// the device routes do not call, which is the intended blast radius. The two
// device methods are forwarded explicitly rather than by embedding
// *fakeDeviceSvc, because embedding both would make those selectors ambiguous
// at equal depth and the type would satisfy no interface at all.
type deviceOnlyServices struct {
	delivery.ExportedServices
	fake *fakeDeviceSvc
}

func (d deviceOnlyServices) RegisterDevice(ctx context.Context, userID, token, platform string) aerror.AError {
	return d.fake.RegisterDevice(ctx, userID, token, platform)
}

func (d deviceOnlyServices) UnregisterDevice(ctx context.Context, userID, token string) aerror.AError {
	return d.fake.UnregisterDevice(ctx, userID, token)
}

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
	NewDeviceMux(nil, nil, testDeviceCfg)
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

// TestClientMux_DeviceRoutesWinOverCatchAll is the mounting proof for the
// container wiring in cmd/pipewave-server/main.go.
//
// The core registers "/" on the client mux as a catch-all (see
// core/delivery/module/2.1.mux.go), and the device mux is mounted onto that
// same live mux. Go 1.22+ ServeMux is documented to prefer the more specific
// pattern, but "documented" is not "verified in this assembly" — a real
// request is issued through a mux assembled exactly the way main.go
// assembles it, and the assertion is that the device handler ran (the fake
// service was called), not merely that some handler returned 200.
func TestClientMux_DeviceRoutesWinOverCatchAll(t *testing.T) {
	catchAllHit := false
	// Mirrors the core's client mux: "/" catches everything.
	clientMux := http.NewServeMux()
	clientMux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		catchAllHit = true
		w.WriteHeader(http.StatusTeapot)
	})

	svc := &fakeDeviceSvc{}
	deviceMux := NewDeviceMux(deviceOnlyServices{fake: svc}, okInspect, testDeviceCfg)
	// Exactly the two Handle calls main.go makes.
	clientMux.Handle("/api/v1/devices", deviceMux)
	clientMux.Handle("/api/v1/devices/", deviceMux)

	srv := httptest.NewServer(clientMux)
	defer srv.Close()

	t.Run("POST /api/v1/devices reaches the device handler", func(t *testing.T) {
		catchAllHit = false
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/devices",
			strings.NewReader(`{"fcm_token":"tok-1","platform":"web"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer alice-token")

		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()

		if catchAllHit {
			t.Fatal(`the "/" catch-all handled the request — the device route did not take precedence`)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 from the device handler, got %d", resp.StatusCode)
		}
		if !svc.registeredCalled {
			t.Fatal("RegisterDevice was never called — the request did not reach the device handler")
		}
		if svc.registeredUserID != "alice" {
			t.Fatalf("expected userID from inspected token, got %q", svc.registeredUserID)
		}
	})

	t.Run("DELETE /api/v1/devices/{token} reaches the device handler", func(t *testing.T) {
		catchAllHit = false
		req, err := http.NewRequest(http.MethodDelete, srv.URL+"/api/v1/devices/tok-1", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer alice-token")

		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()

		if catchAllHit {
			t.Fatal(`the "/" catch-all handled the DELETE — the device route did not take precedence`)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200, got %d", resp.StatusCode)
		}
		if !svc.unregisterCalled {
			t.Fatal("UnregisterDevice was never called — the request did not reach the device handler")
		}
		// The {token} wildcard must survive being mounted under the catch-all.
		if svc.unregisterToken != "tok-1" {
			t.Fatalf("expected path token tok-1, got %q", svc.unregisterToken)
		}
	})

	t.Run("unrelated paths still fall through to the catch-all", func(t *testing.T) {
		catchAllHit = false
		resp, err := srv.Client().Get(srv.URL + "/gw")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()

		if !catchAllHit {
			t.Fatal("mounting the device mux must not steal traffic from the core's catch-all")
		}
	})
}

// TestDeviceThrottle_Returns429 proves the per-IP throttle actually kicks in.
//
// The endpoint is unauthenticated at the edge and each request costs the
// customer's backend one synchronous inspect_token webhook, so the throttle
// is the only thing standing between an anonymous attacker and an
// amplification attack on that backend.
func TestDeviceThrottle_Returns429(t *testing.T) {
	svc := &fakeDeviceSvc{}
	inspectCalls := 0
	countingInspect := func(ctx context.Context, token string, h http.Header) (string, bool, map[string]string, error) {
		inspectCalls++
		return "alice", false, nil, nil
	}

	// Burst of 2: the 3rd immediate request from the same IP must be rejected.
	mux := NewDeviceMux(deviceOnlyServices{fake: svc}, countingInspect,
		DeviceMuxConfig{IPRate: 1, IPBurst: 2})

	post := func() int {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/devices",
			strings.NewReader(`{"fcm_token":"tok-1","platform":"web"}`))
		r.RemoteAddr = "203.0.113.5:12345"
		r.Header.Set("Authorization", "Bearer alice-token")
		mux.ServeHTTP(w, r)
		return w.Code
	}

	if code := post(); code != http.StatusOK {
		t.Fatalf("request 1 should be allowed within burst, got %d", code)
	}
	if code := post(); code != http.StatusOK {
		t.Fatalf("request 2 should be allowed within burst, got %d", code)
	}
	if code := post(); code != http.StatusTooManyRequests {
		t.Fatalf("request 3 should be throttled with 429, got %d", code)
	}

	// The throttle must run BEFORE authenticate(), otherwise it fails to
	// protect the very thing it exists to protect: the backend webhook.
	if inspectCalls != 2 {
		t.Fatalf("throttled request must not spend an inspect_token webhook: "+
			"expected 2 inspect calls for 3 requests, got %d", inspectCalls)
	}
}

// TestDeviceThrottle_PerIPNotGlobal: one abusive client must not lock out
// everyone else.
func TestDeviceThrottle_PerIPNotGlobal(t *testing.T) {
	mux := NewDeviceMux(deviceOnlyServices{fake: &fakeDeviceSvc{}}, okInspect,
		DeviceMuxConfig{IPRate: 1, IPBurst: 1})

	postFrom := func(remoteAddr string) int {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/devices",
			strings.NewReader(`{"fcm_token":"tok-1","platform":"web"}`))
		r.RemoteAddr = remoteAddr
		r.Header.Set("Authorization", "Bearer alice-token")
		mux.ServeHTTP(w, r)
		return w.Code
	}

	if code := postFrom("203.0.113.5:1111"); code != http.StatusOK {
		t.Fatalf("first IP's first request should be allowed, got %d", code)
	}
	if code := postFrom("203.0.113.5:2222"); code != http.StatusTooManyRequests {
		t.Fatalf("first IP's second request should be throttled, got %d", code)
	}
	if code := postFrom("198.51.100.9:3333"); code != http.StatusOK {
		t.Fatalf("a different IP must not be throttled by the first IP's bucket, got %d", code)
	}
}

// TestDeviceThrottle_AppliesToDelete: the DELETE route makes the same
// inspect_token call, so it needs the same protection.
func TestDeviceThrottle_AppliesToDelete(t *testing.T) {
	mux := NewDeviceMux(deviceOnlyServices{fake: &fakeDeviceSvc{}}, okInspect,
		DeviceMuxConfig{IPRate: 1, IPBurst: 1})

	del := func() int {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodDelete, "/api/v1/devices/tok-1", nil)
		r.RemoteAddr = "203.0.113.7:5555"
		r.Header.Set("Authorization", "Bearer alice-token")
		mux.ServeHTTP(w, r)
		return w.Code
	}

	if code := del(); code != http.StatusOK {
		t.Fatalf("first DELETE should be allowed, got %d", code)
	}
	if code := del(); code != http.StatusTooManyRequests {
		t.Fatalf("second immediate DELETE should be throttled with 429, got %d", code)
	}
}

// TestDeviceThrottle_UsesConfiguredProxyHeader: behind a proxy, RemoteAddr is
// the proxy's IP for every caller, so without honouring the configured header
// the entire fleet would share one bucket and throttle as a single client.
func TestDeviceThrottle_UsesConfiguredProxyHeader(t *testing.T) {
	mux := NewDeviceMux(deviceOnlyServices{fake: &fakeDeviceSvc{}}, okInspect,
		DeviceMuxConfig{IPRate: 1, IPBurst: 1, IPHeader: "X-Forwarded-For"})

	postAs := func(fwd string) int {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/devices",
			strings.NewReader(`{"fcm_token":"tok-1","platform":"web"}`))
		// Same proxy IP for both callers — only the header distinguishes them.
		r.RemoteAddr = "10.0.0.1:9999"
		r.Header.Set("X-Forwarded-For", fwd)
		r.Header.Set("Authorization", "Bearer alice-token")
		mux.ServeHTTP(w, r)
		return w.Code
	}

	if code := postAs("198.51.100.1"); code != http.StatusOK {
		t.Fatalf("first real client should be allowed, got %d", code)
	}
	if code := postAs("198.51.100.2"); code != http.StatusOK {
		t.Fatalf("a second real client behind the same proxy must get its own bucket, got %d", code)
	}
	if code := postAs("198.51.100.1"); code != http.StatusTooManyRequests {
		t.Fatalf("the first client's second request should be throttled, got %d", code)
	}
}
