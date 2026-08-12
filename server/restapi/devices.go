package restapi

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/pipewave-dev/go-pkg/core/delivery"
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
	UnregisterDevice(ctx context.Context, token string) aerror.AError
}

// validDevicePlatforms must match the allowlist enforced by the service
// layer (core/delivery/module/3.get_service.go) exactly.
var validDevicePlatforms = map[string]bool{
	"web":     true,
	"ios":     true,
	"android": true,
}

type registerDeviceReq struct {
	FCMToken string `json:"fcm_token"`
	Platform string `json:"platform"`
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
func NewDeviceMux(svc delivery.ExportedServices, inspect InspectTokenFn) *http.ServeMux {
	h := &deviceHandlers{svc: svc, inspect: inspect}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/devices", h.register)
	mux.HandleFunc("DELETE /api/v1/devices/{token}", h.unregister)
	return mux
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
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBadRequest(w, "invalid JSON body")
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
	// request body has no user_id field at all, so a caller cannot even
	// attempt to smuggle one through decoding.
	if aErr := h.svc.RegisterDevice(r.Context(), userID, req.FCMToken, req.Platform); aErr != nil {
		writeAError(w, aErr)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"registered": true})
}

func (h *deviceHandlers) unregister(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authenticate(w, r); !ok {
		return
	}

	token := r.PathValue("token")
	if token == "" {
		writeBadRequest(w, "token is required")
		return
	}

	if aErr := h.svc.UnregisterDevice(r.Context(), token); aErr != nil {
		writeAError(w, aErr)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"unregistered": true})
}
