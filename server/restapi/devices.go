package restapi

import (
	"context"
	"net/http"

	"golang.org/x/time/rate"

	"github.com/pipewave-dev/go-pkg/core/delivery"
	"github.com/pipewave-dev/go-pkg/pkg/iplimit"
	"github.com/pipewave-dev/go-pkg/shared/aerror"
)

// InspectTokenFn authenticates an end-user request and returns their user id.
//
// types.Fns.InspectToken is declared as an inline anonymous function type
// (export/types/fns.go), not a named alias, so this type is declared here to
// give it a name in this package.
type InspectTokenFn = func(ctx context.Context, token string, headers http.Header) (username string, isAnonymous bool, metadata map[string]string, err error)

// deviceSvc is the narrow slice of delivery.ExportedServices this file needs.
// Keeping it narrow lets tests supply a small fake instead of the full
// ExportedServices surface.
type deviceSvc interface {
	RegisterDevice(ctx context.Context, userID string, token string, platform string) aerror.AError
	UnregisterDevice(ctx context.Context, userID string, token string) aerror.AError
}

// validDevicePlatforms must match the allowlist enforced by the service
// layer (core/delivery/module/3.get_service.go) exactly.
var validDevicePlatforms = map[string]bool{
	"web":     true,
	"ios":     true,
	"android": true,
}

// registerDeviceReq deliberately has no user_id field. decodeBody rejects
// unknown fields (see respond.go), so a client that tries to smuggle a
// user_id in the body gets a 400, not a silently-ignored field — there is
// structurally nowhere for it to land, and RegisterDevice only ever receives
// the userID returned by authenticate() from the inspected token.
type registerDeviceReq struct {
	FCMToken string `json:"fcm_token"`
	Platform string `json:"platform"`
}

// DeviceMuxConfig tunes the per-IP throttle in front of the device endpoints.
// The zero value is not usable — the container fills it from
// RATE_LIMITER.DEVICE_IP_RATE / DEVICE_IP_BURST, which carry defaults.
type DeviceMuxConfig struct {
	// IPRate/IPBurst bound requests per client IP. See the throttle rationale
	// on NewDeviceMux.
	IPRate  int
	IPBurst int
	// IPHeader is the proxy header carrying the real client IP (e.g.
	// X-Forwarded-For). Empty means trust RemoteAddr only. Must match
	// EXTRACT_HEADER.IP_HEADER, otherwise every request behind a proxy shares
	// one bucket (the proxy's IP) and the whole fleet throttles as one client.
	IPHeader string
}

// NewDeviceMux builds the device-registration API.
//
// Unlike every other REST endpoint in this package, these are CLIENT-facing:
// they are called by the end user's browser, not by the customer's backend,
// so they authenticate with the user's own token via InspectToken rather
// than the admin API key (see requireAPIKey in mux.go). The user id comes
// from the inspected token and is NEVER read from the request body —
// otherwise any caller could register a device against someone else's user
// id and hijack their notifications.
//
// Because there is no API key at the edge, every request reaching these
// handlers costs the customer's backend ONE synchronous inspect_token
// webhook — an attacker needs no credentials to make Pipewave hammer that
// backend. So the routes sit behind a per-IP throttle, exactly as
// /issue-tmp-token does for the same reason (both share pkg/iplimit).
func NewDeviceMux(svc delivery.ExportedServices, inspect InspectTokenFn, cfg DeviceMuxConfig) *http.ServeMux {
	// Fail closed at construction, not at request time: this is an
	// unauthenticated, internet-facing endpoint, so a misconfigured deployment
	// (nil InspectToken) must never reach a live request path — that would
	// nil-panic on every POST. Failing at wire-up surfaces the misconfiguration
	// immediately instead of on first traffic.
	if inspect == nil {
		panic("restapi: NewDeviceMux requires a non-nil InspectToken")
	}

	h := &deviceHandlers{svc: svc, inspect: inspect}
	throttle := newDeviceThrottle(cfg)

	mux := http.NewServeMux()
	mux.Handle("POST /api/v1/devices", throttle(http.HandlerFunc(h.register)))
	mux.Handle("DELETE /api/v1/devices/{token}", throttle(http.HandlerFunc(h.unregister)))
	return mux
}

// newDeviceThrottle returns middleware rejecting over-rate callers with 429,
// before the handler can spend an inspect_token webhook on them.
func newDeviceThrottle(cfg DeviceMuxConfig) func(http.Handler) http.Handler {
	limiter := iplimit.New(rate.Limit(cfg.IPRate), cfg.IPBurst)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Throttle first: the point is to not reach authenticate(), which
			// is what makes the outbound webhook call.
			if !limiter.Allow(iplimit.ClientIP(r, cfg.IPHeader)) {
				writeTooManyRequests(w)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

type deviceHandlers struct {
	svc     deviceSvc
	inspect InspectTokenFn
}

// authenticate resolves the caller's user id from their own token, or writes
// an error response and returns ok=false.
func (h *deviceHandlers) authenticate(w http.ResponseWriter, r *http.Request) (userID string, ok bool) {
	authHeader := r.Header.Get("Authorization")
	if authHeader == "" {
		writeUnauthorized(w)
		return "", false
	}
	// Defensive: NewDeviceMux already panics on a nil inspect at construction
	// time, but this handler can also be exercised directly in tests (as
	// deviceHandlers{...}) bypassing that guard. Never let a nil func value
	// reach a call on an unauthenticated path — fail closed instead of
	// panicking.
	if h.inspect == nil {
		writeUnauthorized(w)
		return "", false
	}
	uid, isAnonymous, _, err := h.inspect(r.Context(), authHeader, r.Header)
	if err != nil {
		writeUnauthorized(w)
		return "", false
	}
	// An anonymous session can still carry a non-empty user id (see
	// server/fns/fns.go inspectToken), so isAnonymous must be checked
	// explicitly — checking only for an empty uid is not sufficient to
	// reject anonymous sessions. An anonymous session has no stable
	// identity to attach a device to.
	if isAnonymous || uid == "" {
		writeUnauthorized(w)
		return "", false
	}
	return uid, true
}

func (h *deviceHandlers) register(w http.ResponseWriter, r *http.Request) {
	userID, ok := h.authenticate(w, r)
	if !ok {
		return
	}

	var req registerDeviceReq
	if !decodeBody(w, r, &req) {
		return
	}
	if req.FCMToken == "" {
		writeBadRequest(w, "fcm_token is required")
		return
	}
	if !validDevicePlatforms[req.Platform] {
		writeBadRequest(w, "platform must be one of: web, ios, android")
		return
	}

	// userID comes from the inspected token above, never from req — the
	// request body has no user_id field at all, so a caller cannot smuggle
	// one through decoding (and decodeBody's DisallowUnknownFields would
	// reject an attempt to add one anyway).
	if aErr := h.svc.RegisterDevice(r.Context(), userID, req.FCMToken, req.Platform); aErr != nil {
		writeAError(w, aErr)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"registered": true})
}

func (h *deviceHandlers) unregister(w http.ResponseWriter, r *http.Request) {
	userID, ok := h.authenticate(w, r)
	if !ok {
		return
	}

	token := r.PathValue("token")
	if token == "" {
		writeBadRequest(w, "token is required")
		return
	}

	// userID comes from the inspected token, never from the path or body —
	// this is what stops alice from deleting bob's device by supplying his
	// token: the store only deletes rows where user_id matches userID.
	if aErr := h.svc.UnregisterDevice(r.Context(), userID, token); aErr != nil {
		writeAError(w, aErr)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"unregistered": true})
}
