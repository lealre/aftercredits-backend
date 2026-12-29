package api

import (
	"encoding/json"
	"net/http"

	"github.com/lealre/movies-backend/internal/logx"
	"github.com/lealre/movies-backend/internal/services/accounts"
	"github.com/lealre/movies-backend/internal/services/users"
)

// The same sentence answers every request that might otherwise reveal whether
// an address has an account.
const (
	signupAcceptedMessage = "If this email can be used, a confirmation link is on its way"
	mailIfExistsMessage   = "If this email has an account, a link is on its way"
)

// maxAccountBody bounds the public, unauthenticated request bodies.
const maxAccountBody = 4 << 10

func decodeAccountBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxAccountBody)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid JSON in request body")
		return false
	}
	return true
}

// respondAccountError maps a service error to its status, or logs and answers
// 500 for anything the services do not name.
func respondAccountError(w http.ResponseWriter, r *http.Request, err error, what string) {
	if code, ok := accounts.ErrorMap[err]; ok {
		respondWithError(w, code, err.Error())
		return
	}
	if code, ok := users.ErrorMap[err]; ok {
		respondWithError(w, code, err.Error())
		return
	}
	logx.FromContext(r.Context()).ErrorContext(r.Context(), what, "err", err)
	respondWithError(w, http.StatusInternalServerError, "Unexpected error occurred")
}

func (api *API) SignUp(w http.ResponseWriter, r *http.Request) {
	var req accounts.SignupRequest
	if !decodeAccountBody(w, r, &req) {
		return
	}
	if err := accounts.SignUp(api.Db, api.Mailer, r.Context(), req); err != nil {
		respondAccountError(w, r, err, "failed to sign up")
		return
	}
	respondWithJSON(w, http.StatusAccepted, DefaultResponse{Message: signupAcceptedMessage})
}

func (api *API) VerifyEmail(w http.ResponseWriter, r *http.Request) {
	var req accounts.TokenRequest
	if !decodeAccountBody(w, r, &req) {
		return
	}
	if err := accounts.VerifyEmail(api.Db, r.Context(), req.Token); err != nil {
		respondAccountError(w, r, err, "failed to verify email")
		return
	}
	respondWithJSON(w, http.StatusOK, DefaultResponse{Message: "Email confirmed"})
}

func (api *API) ResendVerification(w http.ResponseWriter, r *http.Request) {
	var req accounts.EmailRequest
	if !decodeAccountBody(w, r, &req) {
		return
	}
	if err := accounts.ResendConfirmation(api.Db, api.Mailer, r.Context(), req.Email); err != nil {
		respondAccountError(w, r, err, "failed to resend the confirmation")
		return
	}
	respondWithJSON(w, http.StatusAccepted, DefaultResponse{Message: mailIfExistsMessage})
}

func (api *API) ForgotPassword(w http.ResponseWriter, r *http.Request) {
	var req accounts.EmailRequest
	if !decodeAccountBody(w, r, &req) {
		return
	}
	if err := accounts.ForgotPassword(api.Db, api.Mailer, r.Context(), req.Email); err != nil {
		respondAccountError(w, r, err, "failed to start a password reset")
		return
	}
	respondWithJSON(w, http.StatusAccepted, DefaultResponse{Message: mailIfExistsMessage})
}

func (api *API) ResetPassword(w http.ResponseWriter, r *http.Request) {
	var req accounts.ResetPasswordRequest
	if !decodeAccountBody(w, r, &req) {
		return
	}
	if err := accounts.ResetPassword(api.Db, r.Context(), req); err != nil {
		respondAccountError(w, r, err, "failed to reset the password")
		return
	}
	respondWithJSON(w, http.StatusOK, DefaultResponse{Message: "Password updated"})
}
