package api

import (
	"github.com/lealre/movies-backend/internal/mail"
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

type API struct {
	Db       store.Store
	Secret   *string
	Provider titleprovider.Provider

	// Mailer delivers confirmation, reset and invitation mail. Never nil: the
	// server sets a log-only sender when none is given.
	Mailer mail.Sender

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
	// Self-service account flows. Each is reachable without a token by
	// necessity (the caller has no account yet, or cannot log in). Sign-up is
	// additionally gated by SIGNUP_ENABLED inside the service; the rest prove
	// their right with a mailed single-use token, or only ever trigger a mail
	// to an address that already has an account.
	"POST /signup":                   true,
	"POST /auth/verify-email":        true,
	"POST /auth/resend-verification": true,
	"POST /auth/forgot-password":     true,
	"POST /auth/reset-password":      true,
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
