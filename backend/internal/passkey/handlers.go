package passkey

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"catetin-backend/internal/auth"
)

// A credential response carries an attestation object and client data; 64
// KiB is far above any real one.
const maxBody = 64 << 10

type finishRegistrationRequest struct {
	CeremonyID string          `json:"ceremonyId"`
	Name       string          `json:"name"`
	Credential json.RawMessage `json:"credential"`
}

type finishLoginRequest struct {
	CeremonyID string          `json:"ceremonyId"`
	Credential json.RawMessage `json:"credential"`
}

type passkeyResponse struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	CreatedAt  string  `json:"createdAt"`
	LastUsedAt *string `json:"lastUsedAt,omitempty"`
}

func toResponse(c Credential) passkeyResponse {
	r := passkeyResponse{ID: c.ID, Name: c.Name, CreatedAt: c.CreatedAt.UTC().Format(time.RFC3339)}
	if c.LastUsedAt != nil {
		s := c.LastUsedAt.UTC().Format(time.RFC3339)
		r.LastUsedAt = &s
	}
	return r
}

// A nil *Service means passkeys are not configured (WEBAUTHN_RP_ID unset):
// every route answers 503.
func available(w http.ResponseWriter, svc *Service) bool {
	if svc == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "passkeys are not configured on this server"})
		return false
	}
	return true
}

func userID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "not authenticated"})
	}
	return id, ok
}

// BeginRegistrationHandler handles POST /auth/passkeys/register/begin
// (signed in). The publicKey object goes to the platform authenticator.
func BeginRegistrationHandler(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !available(w, svc) {
			return
		}
		uid, ok := userID(w, r)
		if !ok {
			return
		}
		id, options, err := svc.BeginRegistration(r.Context(), uid)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ceremonyId": id, "publicKey": options})
	}
}

// FinishRegistrationHandler handles POST /auth/passkeys/register/finish
// {ceremonyId, name?, credential} (signed in) -> 201 passkey.
func FinishRegistrationHandler(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !available(w, svc) {
			return
		}
		uid, ok := userID(w, r)
		if !ok {
			return
		}
		var req finishRegistrationRequest
		if !decode(w, r, &req) {
			return
		}
		if req.CeremonyID == "" || len(req.Credential) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ceremonyId and credential are required"})
			return
		}
		c, err := svc.FinishRegistration(r.Context(), uid, req.CeremonyID, req.Name, req.Credential)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, toResponse(c))
	}
}

// ListHandler handles GET /auth/passkeys (signed in).
func ListHandler(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !available(w, svc) {
			return
		}
		uid, ok := userID(w, r)
		if !ok {
			return
		}
		cs, err := svc.List(r.Context(), uid)
		if err != nil {
			writeError(w, err)
			return
		}
		out := make([]passkeyResponse, 0, len(cs))
		for _, c := range cs {
			out = append(out, toResponse(c))
		}
		writeJSON(w, http.StatusOK, map[string]any{"passkeys": out})
	}
}

// DeleteHandler handles DELETE /auth/passkeys/{id} (signed in, own only).
func DeleteHandler(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !available(w, svc) {
			return
		}
		uid, ok := userID(w, r)
		if !ok {
			return
		}
		if err := svc.Delete(r.Context(), uid, r.PathValue("id")); err != nil {
			writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// BeginLoginHandler handles POST /auth/passkeys/login/begin (public).
func BeginLoginHandler(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !available(w, svc) {
			return
		}
		id, options, err := svc.BeginLogin(r.Context())
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ceremonyId": id, "publicKey": options})
	}
}

// FinishLoginHandler handles POST /auth/passkeys/login/finish
// {ceremonyId, credential} (public) -> 200 with a session.
func FinishLoginHandler(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !available(w, svc) {
			return
		}
		var req finishLoginRequest
		if !decode(w, r, &req) {
			return
		}
		if req.CeremonyID == "" || len(req.Credential) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ceremonyId and credential are required"})
			return
		}
		result, err := svc.FinishLogin(r.Context(), req.CeremonyID, req.Credential)
		if err != nil {
			writeError(w, err)
			return
		}
		auth.WriteAuthResult(w, r, http.StatusOK, result)
	}
}

func writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidResponse), errors.Is(err, ErrCeremony), errors.Is(err, ErrNameTooLong):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, ErrTooMany), errors.Is(err, ErrDuplicate):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	case errors.Is(err, ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
	default:
		slog.Error("passkey request failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
	}
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	defer r.Body.Close()
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(dst); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
