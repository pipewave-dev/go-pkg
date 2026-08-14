package moduledelivery

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	types "github.com/pipewave-dev/go-pkg/export/types"
	mm "github.com/pipewave-dev/go-pkg/pkg/mux-middleware"
	configprovider "github.com/pipewave-dev/go-pkg/provider/config-provider"
)

// newCorsTestModuleDelivery builds a moduleDelivery with just enough wiring
// to exercise WsMiddlewares: a real ConfigStore (so Cors.IsAllowedOrigin is
// the production logic, not a stub) and a real MiddlewareProvider (so
// RequestID/CORS chaining is the production chain(), not a hand-rolled one).
// Everything else on moduleDelivery is left zero-valued/nil, which is safe
// because WsMiddlewares only touches m.c and m.mw.
func newCorsTestModuleDelivery(allowedOrigin string) *moduleDelivery {
	cfg := configprovider.FromGoStruct(types.EnvType{
		Info:              &types.InfoT{Env: "test"},
		AnonymousInstance: &types.AnonymousInstanceT{Secret: "test-secret"},
		Cors: &types.CorsT{
			Enabled:        true,
			ExactlyOrigins: []string{allowedOrigin},
		},
	})

	return &moduleDelivery{
		c:  cfg,
		mw: mm.NewMiddlewareProvider(&mm.MWConfig{}),
	}
}

// deviceMuxStub mirrors the two Handle patterns
// cmd/pipewave-server/main.go registers for the real *restapi.deviceMux: it
// only ever wires up POST /api/v1/devices and DELETE /api/v1/devices/{token}.
// A bare stub is enough here because this test's target is the CORS/preflight
// behaviour added by wrapping the mux, not the device handlers themselves —
// those already have their own coverage in server/restapi/devices_test.go.
func deviceMuxStub() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/devices", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("DELETE /api/v1/devices/{token}", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	return mux
}

// TestWsMiddlewares_DeviceMux_CORS is the regression test for the CORS fix in
// commit 3e3b0a9 (cmd/pipewave-server/main.go:214-216). Before that fix the
// device mux was mounted bare on the client mux ("/api/v1/devices" wins over
// the core's "/" catch-all per Go 1.22+ ServeMux precedence, which is what
// TestClientMux_DeviceRoutesWinOverCatchAll in server/restapi covers), which
// meant it never went through WsMiddlewares at all: no RequestID, no CORS.
// An OPTIONS preflight would hit the bare mux directly — which registers only
// POST and DELETE — and get a 405 with no Access-Control-Allow-Origin header,
// so no cross-origin browser could ever complete a preflight for this
// endpoint. This test builds the mux exactly the way main.go does (bare mux
// wrapped in WsMiddlewares) and asserts the full behaviour, not just a status
// code: an allowed origin's preflight gets 204 + the CORS headers browsers
// actually check, a disallowed origin's preflight gets no
// Access-Control-Allow-Origin at all, and a real cross-origin DELETE also
// carries the header.
//
// Sanity-checked: temporarily mounting deviceMuxStub() bare (i.e. skipping
// the WsMiddlewares wrap, replicating the pre-fix code) makes every subtest
// here fail — see task-7-report.md for the observed failure output.
func TestWsMiddlewares_DeviceMux_CORS(t *testing.T) {
	const allowedOrigin = "https://app.example.com"
	const disallowedOrigin = "https://evil.example.com"

	d := newCorsTestModuleDelivery(allowedOrigin)

	clientMux := http.NewServeMux()
	clientMux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})

	wrapped := d.WsMiddlewares(deviceMuxStub())
	clientMux.Handle("/api/v1/devices", wrapped)
	clientMux.Handle("/api/v1/devices/", wrapped)

	srv := httptest.NewServer(clientMux)
	defer srv.Close()

	t.Run("OPTIONS preflight from allowed origin gets 204 with CORS headers", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodOptions, srv.URL+"/api/v1/devices", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", allowedOrigin)
		req.Header.Set("Access-Control-Request-Method", "POST")

		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("expected 204 for preflight, got %d", resp.StatusCode)
		}
		if got := resp.Header.Get("Access-Control-Allow-Origin"); got != allowedOrigin {
			t.Fatalf("expected Access-Control-Allow-Origin %q, got %q", allowedOrigin, got)
		}
		allowMethods := resp.Header.Get("Access-Control-Allow-Methods")
		if !containsMethod(allowMethods, "POST") {
			t.Fatalf("expected Access-Control-Allow-Methods to include POST, got %q", allowMethods)
		}
		if !containsMethod(allowMethods, "DELETE") {
			t.Fatalf("expected Access-Control-Allow-Methods to include DELETE (required for "+
				"DELETE /api/v1/devices/{token}), got %q", allowMethods)
		}
	})

	t.Run("OPTIONS preflight from disallowed origin gets no CORS header", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodOptions, srv.URL+"/api/v1/devices", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", disallowedOrigin)
		req.Header.Set("Access-Control-Request-Method", "POST")

		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()

		if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("disallowed origin must not get Access-Control-Allow-Origin, got %q", got)
		}
	})

	t.Run("real cross-origin DELETE carries Access-Control-Allow-Origin", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodDelete, srv.URL+"/api/v1/devices/abc", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", allowedOrigin)

		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 from the device handler, got %d", resp.StatusCode)
		}
		if got := resp.Header.Get("Access-Control-Allow-Origin"); got != allowedOrigin {
			t.Fatalf("expected Access-Control-Allow-Origin %q on the real request, got %q", allowedOrigin, got)
		}
	})
}

func containsMethod(allowHeader, method string) bool {
	for _, m := range strings.Split(allowHeader, ",") {
		if strings.TrimSpace(m) == method {
			return true
		}
	}
	return false
}
