package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"github.com/lealre/movies-backend/internal/auth"
	"github.com/lealre/movies-backend/internal/logx"
	"github.com/lealre/movies-backend/internal/services/accounts"
	"github.com/lealre/movies-backend/internal/services/users"
)

// AuthConfigResponse tells the web app which sign-in to show.
type AuthConfigResponse struct {
	// Provider is "oidc" when sign-in goes through the identity provider and
	// "password" when the application checks passwords itself.
	Provider string `json:"provider"`
	// Invites is true when group owners can invite people by email.
	Invites bool `json:"invites"`
}

func (api *API) AuthConfig(w http.ResponseWriter, _ *http.Request) {
	provider := "password"
	if api.OIDC != nil {
		provider = "oidc"
	}
	respondWithJSON(w, http.StatusOK, AuthConfigResponse{Provider: provider, Invites: api.Mail != nil})
}

// The reason codes the web app's login page understands. Only these fixed
// codes ever travel in a URL: nothing the provider or a user supplied is put
// there to be rendered.
const (
	reasonFailed     = "failed"
	reasonUnverified = "unverified"
	reasonDisabled   = "disabled"
	reasonConflict   = "conflict"
)

func (api *API) redirectToLogin(w http.ResponseWriter, r *http.Request, reason string) {
	http.Redirect(w, r, api.AppBaseURL+"/login?reason="+reason, http.StatusFound)
}

// OIDCLogin starts a sign-in: it remembers the attempt in a signed cookie and
// sends the browser to the provider. ?signup=1 asks the provider to open on
// its registration page.
func (api *API) OIDCLogin(w http.ResponseWriter, r *http.Request) {
	if api.OIDC == nil {
		http.NotFound(w, r)
		return
	}
	// After a sign-in this application refused, the next one must open on the
	// provider's login page: otherwise the provider silently offers the same
	// refused identity again, and the person cannot choose another.
	fresh := api.OIDC.TakeRefused(w, r)
	target, flow, err := api.OIDC.Start(r.Context(), r.URL.Query().Get("signup") == "1", fresh)
	if err != nil {
		logx.FromContext(r.Context()).ErrorContext(r.Context(), "failed to start the sign-in", "err", err)
		api.redirectToLogin(w, r, reasonFailed)
		return
	}
	api.OIDC.SetFlowCookie(w, r, []byte(*api.Secret), flow)
	w.Header().Set("Cache-Control", "no-store")
	// The address is the configured provider's own authorization endpoint;
	// the request only chooses between its login and its registration page.
	http.Redirect(w, r, target, http.StatusFound) // #nosec G710 -- host comes from configuration, not from the request
}

// OIDCCallback receives the browser back from the provider. On success it
// sends the browser to the web app with a single-use code in the URL fragment
// (a fragment is never sent to a server or written to an access log); the web
// app trades that code for its session at POST /auth/exchange.
func (api *API) OIDCCallback(w http.ResponseWriter, r *http.Request) {
	if api.OIDC == nil {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	logger := logx.FromContext(ctx)
	w.Header().Set("Cache-Control", "no-store")

	q := r.URL.Query()
	flow, ok := api.OIDC.ReadFlowCookie(w, r, []byte(*api.Secret), q.Get("state"))
	if !ok {
		logger.WarnContext(ctx, "sign-in callback without a valid flow cookie")
		api.redirectToLogin(w, r, reasonFailed)
		return
	}
	if q.Get("error") != "" || q.Get("code") == "" {
		// The person cancelled, or the provider refused. Its own error text is
		// logged in a bounded form and never shown.
		logger.WarnContext(ctx, "sign-in refused by the provider", "error", truncate(q.Get("error"), 64))
		api.redirectToLogin(w, r, reasonFailed)
		return
	}

	identity, err := api.OIDC.Finish(ctx, flow, q.Get("state"), q.Get("code"))
	if err != nil {
		logger.WarnContext(ctx, "sign-in could not be completed", "err", err)
		api.redirectToLogin(w, r, reasonFailed)
		return
	}

	user, err := accounts.ResolveIdentity(api.Db, ctx, identity)
	if err != nil {
		if errors.Is(err, accounts.ErrEmailNotVerified) || errors.Is(err, accounts.ErrAccountDisabled) || errors.Is(err, accounts.ErrIdentityConflict) {
			api.OIDC.MarkRefused(w)
		}
		switch {
		case errors.Is(err, accounts.ErrEmailNotVerified):
			api.redirectToLogin(w, r, reasonUnverified)
		case errors.Is(err, accounts.ErrAccountDisabled):
			api.redirectToLogin(w, r, reasonDisabled)
		case errors.Is(err, accounts.ErrIdentityConflict):
			api.redirectToLogin(w, r, reasonConflict)
		default:
			logger.ErrorContext(ctx, "failed to resolve the signed-in account", "err", err)
			api.redirectToLogin(w, r, reasonFailed)
		}
		return
	}

	api.OIDC.RememberSession(w, identity.IDToken)
	code := api.LoginCodes.Issue(user.Id)
	http.Redirect(w, r, api.AppBaseURL+"/auth/complete#code="+url.QueryEscape(code), http.StatusFound)
}

type exchangeRequest struct {
	Code string `json:"code"`
}

// OIDCExchange trades the single-use code from the callback for the same
// response a password login gives: the account plus its access token.
func (api *API) OIDCExchange(w http.ResponseWriter, r *http.Request) {
	if api.OIDC == nil {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	logger := logx.FromContext(ctx)

	var req exchangeRequest
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid JSON in request body")
		return
	}
	userId, ok := api.LoginCodes.Redeem(req.Code)
	if !ok {
		respondWithError(w, http.StatusUnauthorized, "This sign-in has expired; start again")
		return
	}
	userDb, err := api.Db.GetUserById(ctx, userId)
	if err != nil || !userDb.IsActive {
		respondWithError(w, http.StatusUnauthorized, "This sign-in has expired; start again")
		return
	}
	token, err := auth.MakeJWT(userDb.Id, userDb.TokenVersion, *api.Secret, defaultExpiresAt)
	if err != nil {
		logger.ErrorContext(ctx, "failed to sign the session token", "err", err)
		respondWithError(w, http.StatusInternalServerError, "Unexpected error occurred")
		return
	}
	resp, err := users.BuildLoginResponse(api.Db, ctx, userDb, token)
	if err != nil {
		logger.ErrorContext(ctx, "failed to build login response", "err", err)
		respondWithError(w, http.StatusInternalServerError, "Unexpected error occurred")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respondWithJSON(w, http.StatusOK, resp)
}

// OIDCLogout ends the provider's own session and returns to the web app.
// Without it, "sign out" would be undone by the next click on "sign in",
// which the provider would answer without asking for anything.
func (api *API) OIDCLogout(w http.ResponseWriter, r *http.Request) {
	if api.OIDC == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	target := api.OIDC.LogoutURL(r.Context(), api.AppBaseURL+"/", api.OIDC.ForgetSession(w, r))
	if target == "" {
		target = api.AppBaseURL + "/login"
	}
	// The provider's sign-out endpoint or this application's own login page.
	// What came from the browser (the remembered ID token) is only a query value.
	http.Redirect(w, r, target, http.StatusFound) // #nosec G710 -- host comes from configuration, not from the request
}

func truncate(s string, max int) string {
	if len(s) > max {
		return s[:max]
	}
	return s
}
