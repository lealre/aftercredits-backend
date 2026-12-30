package api

import (
	"github.com/lealre/movies-backend/internal/mail"
	"github.com/lealre/movies-backend/internal/oidcauth"
	"github.com/lealre/movies-backend/internal/services/activity"
	"github.com/lealre/movies-backend/internal/store"
	"github.com/lealre/movies-backend/internal/titleprovider"
)

type ErrorResponse struct {
	StatusCode   int    `json:"statusCode"`
	ErrorMessage string `json:"errorMessage"`
}

type DefaultResponse struct {
	Message string `json:"message"`
}

// LoginCodeAuthority mints and redeems short-lived single-use codes for a user
// id. The in-memory activity.TicketStore satisfies it; like the stream
// tickets, a deployment with more than one backend would need a shared one.
type LoginCodeAuthority interface {
	Issue(userId string) string
	Redeem(code string) (userId string, ok bool)
}

type API struct {
	Db       store.Store
	Secret   *string
	Provider titleprovider.Provider

	// OIDC is nil unless sign-in through an identity provider is configured.
	// When it is set, the provider is the only way in: the password login
	// route refuses, so there is one authentication system, not two.
	OIDC *oidcauth.Authenticator
	// LoginCodes holds the single-use codes that carry a finished sign-in
	// from the provider's redirect to the web app. Set together with OIDC.
	LoginCodes LoginCodeAuthority
	// AppBaseURL is the public address of the web app, where the browser is
	// sent after a sign-in. No trailing slash.
	AppBaseURL string

	// Mail is nil unless outgoing mail is configured. Group invitations exist
	// only when it is set: without it their routes are not registered.
	Mail mail.Sender

	// Stream is nil unless ACTIVITY_FEED_ENABLED is on: the server only builds
	// it — and only registers the two routes that use it — inside the flag
	// branch, so with the feature off there is no hub, no ticket store and no
	// handler that could reach them.
	Stream *activity.Streamer
}

func NewAPI(db store.Store, provider titleprovider.Provider) *API {
	return &API{Db: db, Provider: provider}
}

var PublicPaths = map[string]bool{
	"POST /login": true,
	// Sign-in through the identity provider. All four are reachable without a
	// session by necessity. /auth/login and /auth/callback are browser
	// navigations protected by a signed, single-use flow cookie plus the
	// provider's own state, nonce and PKCE checks; /auth/exchange needs a
	// single-use code minted by a successful callback; /auth/config tells the
	// web app which sign-in to show and reveals nothing else.
	"GET /auth/config":    true,
	"GET /auth/login":     true,
	"GET /auth/callback":  true,
	"POST /auth/exchange": true,
	"GET /auth/logout":    true,
	// What an emailed invitation link may do without a session: describe the
	// invitation, and stop further invitations to its mailbox. Both need the
	// link's secret, which only the mailbox received. Accepting is NOT here.
	"POST /invites/look": true,
	"POST /invites/stop": true,
	// Registration is NOT public. Once the API faces the open internet an
	// unauthenticated POST /users is a free account for every attacker, which is
	// the precondition for most of the authenticated-only attack surface. New
	// accounts are created by an admin (CreateUser enforces the role), so this
	// route now requires a valid admin token like everything else.
	//
	// Public to AuthMiddleware only: EventSource cannot send an Authorization
	// header, so the stream authenticates with a single-use ticket inside the
	// handler instead. POST /activity/stream-ticket, which mints those tickets,
	// is deliberately absent from this map — it needs a real authenticated
	// user, or anyone could mint a ticket for anyone.
	"GET /activity/stream": true,
}
