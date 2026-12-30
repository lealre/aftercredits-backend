package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/lealre/movies-backend/internal/auth"
	"github.com/lealre/movies-backend/internal/logx"
	"github.com/lealre/movies-backend/internal/services/invites"
)

type inviteRequest struct {
	Email string `json:"email"`
}

type inviteTokenRequest struct {
	Token string `json:"token"`
}

func (api *API) mailer() invites.Mailer {
	return invites.Mailer{Sender: api.Mail, AppBaseURL: api.AppBaseURL}
}

// inviteError answers with the service's own status and message when it has
// one, and with a plain 500 otherwise.
func inviteError(w http.ResponseWriter, r *http.Request, err error, what string) {
	for known, code := range invites.ErrorMap {
		if errors.Is(err, known) {
			if known == invites.ErrMailFailed {
				logx.FromContext(r.Context()).ErrorContext(r.Context(), "invitation mail failed", "err", err)
			}
			respondWithError(w, code, formatErrorMessage(known))
			return
		}
	}
	logx.FromContext(r.Context()).ErrorContext(r.Context(), what, "err", err)
	respondWithError(w, http.StatusInternalServerError, "Unexpected error occurred")
}

func decodeSmall(w http.ResponseWriter, r *http.Request, into any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if err := json.NewDecoder(r.Body).Decode(into); err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid JSON body")
		return false
	}
	return true
}

func (api *API) ListGroupInvites(w http.ResponseWriter, r *http.Request) {
	user := auth.GetUserFromContext(r.Context())
	list, err := invites.List(api.Db, r.Context(), r.PathValue("id"), user.Id)
	if err != nil {
		inviteError(w, r, err, "failed to list invitations")
		return
	}
	respondWithJSON(w, http.StatusOK, list)
}

func (api *API) SendGroupInvite(w http.ResponseWriter, r *http.Request) {
	user := auth.GetUserFromContext(r.Context())
	var req inviteRequest
	if !decodeSmall(w, r, &req) {
		return
	}
	invite, err := invites.Send(api.Db, r.Context(), api.mailer(), r.PathValue("id"), *user, req.Email)
	if err != nil {
		inviteError(w, r, err, "failed to send an invitation")
		return
	}
	respondWithJSON(w, http.StatusCreated, invite)
}

func (api *API) ResendGroupInvite(w http.ResponseWriter, r *http.Request) {
	user := auth.GetUserFromContext(r.Context())
	invite, err := invites.Resend(api.Db, r.Context(), api.mailer(), r.PathValue("id"), r.PathValue("inviteId"), *user)
	if err != nil {
		inviteError(w, r, err, "failed to send an invitation again")
		return
	}
	respondWithJSON(w, http.StatusOK, invite)
}

func (api *API) RevokeGroupInvite(w http.ResponseWriter, r *http.Request) {
	user := auth.GetUserFromContext(r.Context())
	if err := invites.Revoke(api.Db, r.Context(), r.PathValue("id"), r.PathValue("inviteId"), user.Id); err != nil {
		inviteError(w, r, err, "failed to cancel an invitation")
		return
	}
	respondWithJSON(w, http.StatusOK, DefaultResponse{Message: "Invitation cancelled"})
}

// LookAtInvite describes the invitation behind an emailed link. It is public
// and changes nothing: mail readers open links on their own.
func (api *API) LookAtInvite(w http.ResponseWriter, r *http.Request) {
	var req inviteTokenRequest
	if !decodeSmall(w, r, &req) {
		return
	}
	preview, err := invites.Look(api.Db, r.Context(), req.Token)
	if err != nil {
		inviteError(w, r, err, "failed to look up an invitation")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respondWithJSON(w, http.StatusOK, preview)
}

func (api *API) AcceptInvite(w http.ResponseWriter, r *http.Request) {
	user := auth.GetUserFromContext(r.Context())
	var req inviteTokenRequest
	if !decodeSmall(w, r, &req) {
		return
	}
	accepted, err := invites.Accept(api.Db, r.Context(), req.Token, *user, api.OIDC != nil)
	if err != nil {
		inviteError(w, r, err, "failed to accept an invitation")
		return
	}
	respondWithJSON(w, http.StatusOK, accepted)
}

// StopInvites records that the mailbox behind a link wants no more
// invitations. Public: the link's secret is the proof of owning the mailbox.
func (api *API) StopInvites(w http.ResponseWriter, r *http.Request) {
	var req inviteTokenRequest
	if !decodeSmall(w, r, &req) {
		return
	}
	if err := invites.Stop(api.Db, r.Context(), req.Token); err != nil {
		inviteError(w, r, err, "failed to stop invitations")
		return
	}
	respondWithJSON(w, http.StatusOK, DefaultResponse{Message: "No more invitations will be sent to this address"})
}
