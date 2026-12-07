package signup

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"catetin-backend/internal/auth"
)

type startRequest struct {
	Phone       string `json:"phone"`
	DisplayName string `json:"displayName"`
	Email       string `json:"email"`
	Password    string `json:"password"`
}

type startResponse struct {
	SignupID  string `json:"signupId"`
	Secret    string `json:"secret"`
	Code      string `json:"code"`
	WALink    string `json:"waLink"`
	ExpiresAt string `json:"expiresAt"`
}

type completeRequest struct {
	SignupID string `json:"signupId"`
	Secret   string `json:"secret"`
}

// StartHandler handles POST /auth/signup/start (public, IP rate limited).
func StartHandler(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req startRequest
		if !decode(w, r, &req) {
			return
		}
		started, err := svc.Start(r.Context(), StartInput{
			Phone: req.Phone, DisplayName: req.DisplayName, Email: req.Email, Password: req.Password,
		})
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, startResponse{
			SignupID: started.ID, Secret: started.Secret, Code: started.Code, WALink: started.WALink,
			ExpiresAt: started.ExpiresAt.UTC().Format(time.RFC3339),
		})
	}
}

// CompleteHandler handles POST /auth/signup/complete, polled by the app:
// 202 while waiting for the WhatsApp message, 200 with a session once, 410
// when the signup expired, 404 for an unknown signup or wrong secret.
func CompleteHandler(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req completeRequest
		if !decode(w, r, &req) {
			return
		}
		if req.SignupID == "" || req.Secret == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "signupId and secret are required"})
			return
		}
		result, status, err := svc.Complete(r.Context(), req.SignupID, req.Secret)
		switch {
		case err != nil:
			writeError(w, err)
		case status == StatusPending:
			writeJSON(w, http.StatusAccepted, map[string]string{"status": string(StatusPending)})
		default:
			auth.WriteAuthResult(w, r, http.StatusOK, result)
		}
	}
}

func writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNameRequired), errors.Is(err, ErrNameTooLong):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, ErrTooManyAttempts):
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": err.Error()})
	case errors.Is(err, ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "signup not found"})
	case errors.Is(err, ErrExpired):
		writeJSON(w, http.StatusGone, map[string]string{"error": err.Error(), "status": string(StatusExpired)})
	case errors.Is(err, ErrUnavailable):
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
	default:
		auth.WriteServiceError(w, err) // phone/email/password validation, taken, or a generic 500
	}
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	if err := dec.Decode(dst); err != nil {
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
