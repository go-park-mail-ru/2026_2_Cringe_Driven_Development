package mcphttp

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/authn"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/oauth"
)

// NewConsentHandler обрабатывает запросы удостоверенного BFF к пользовательским выдачам.
func NewConsentHandler(prefix, clientID string, service *oauth.Service, requirePrincipal func(http.Handler) http.Handler, logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+prefix+"/consents", func(w http.ResponseWriter, r *http.Request) {
		audit := startAudit(r.Context(), logger)
		audit.operation = "oauth.begin"
		audit.grant.ClientID = clientID
		defer audit.finish()
		var values url.Values
		if !decodePrivate(w, r, &values) {
			return
		}
		c, err := service.Begin(r.Context(), values)
		response := &statusRecorder{ResponseWriter: w}
		consentResponse(response, c, err)
		audit.result = strconv.Itoa(response.status)
	})
	register := func(pattern, operation string, run func(http.ResponseWriter, *http.Request, int64)) {
		mux.Handle(pattern, requirePrincipal(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			audit := startAudit(r.Context(), logger)
			audit.operation = operation
			audit.grant.ClientID = clientID
			defer audit.finish()
			principal, ok := authn.FromContext(r.Context())
			if !ok || principal.UserID <= 0 {
				audit.result = "unauthorized"
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			audit.grant.UserID = principal.UserID
			response := &statusRecorder{ResponseWriter: w}
			run(response, r, principal.UserID)
			audit.result = strconv.Itoa(response.status)
		})))
	}
	register("POST "+prefix+"/consents/{id}/preview", "oauth.preview", func(w http.ResponseWriter, r *http.Request, userID int64) {
		var form struct{}
		if !decodePrivate(w, r, &form) {
			return
		}
		view, err := service.ConsentFor(r.Context(), r.PathValue("id"), userID)
		consentResponse(w, view, err)
	})
	register("POST "+prefix+"/consents/{id}/decision", "oauth.decision", func(w http.ResponseWriter, r *http.Request, userID int64) {
		var form struct {
			Approve *bool `json:"approve"`
		}
		if !decodePrivate(w, r, &form) {
			return
		}
		if form.Approve == nil {
			consentResponse(w, nil, oauth.ErrInvalidRequest)
			return
		}
		target, err := service.Decide(r.Context(), r.PathValue("id"), userID, *form.Approve)
		consentResponse(w, map[string]string{"redirect_uri": target}, err)
	})
	register("GET "+prefix+"/grants", "oauth.grants", func(w http.ResponseWriter, r *http.Request, userID int64) {
		grants, err := service.ListGrants(r.Context(), userID)
		consentResponse(w, grants, err)
	})
	register("DELETE "+prefix+"/grants/{id}", "oauth.revoke", func(w http.ResponseWriter, r *http.Request, userID int64) {
		grantID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || grantID <= 0 {
			consentResponse(w, nil, oauth.ErrInvalidRequest)
			return
		}
		consentResponse(w, nil, service.Revoke(r.Context(), userID, grantID))
	})
	return mux
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (w *statusRecorder) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func decodePrivate(w http.ResponseWriter, r *http.Request, target any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	decoder.DisallowUnknownFields()
	var raw json.RawMessage
	if decoder.Decode(&raw) != nil || decoder.Decode(new(any)) != io.EOF || !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		consentResponse(w, nil, oauth.ErrInvalidRequest)
		return false
	}
	fields := json.NewDecoder(bytes.NewReader(raw))
	fields.DisallowUnknownFields()
	if fields.Decode(target) != nil {
		consentResponse(w, nil, oauth.ErrInvalidRequest)
		return false
	}
	return true
}

func consentResponse(w http.ResponseWriter, outcome any, err error) {
	switch {
	case err == nil && outcome == nil:
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
	case err == nil:
		writeJSON(w, http.StatusOK, outcome)
	case errors.Is(err, oauth.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
	case errors.Is(err, oauth.ErrAccessDenied):
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "access_denied"})
	case errors.Is(err, oauth.ErrInvalidScope):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_scope"})
	case errors.Is(err, oauth.ErrInvalidRequest):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
	default:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
	}
}
