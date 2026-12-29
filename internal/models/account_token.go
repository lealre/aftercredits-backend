package models

import "time"

// AccountTokenPurpose says what a mailed single-use link is for.
type AccountTokenPurpose string

const (
	TokenVerifyEmail   AccountTokenPurpose = "verify_email"
	TokenResetPassword AccountTokenPurpose = "reset_password"
)

// AccountToken is a single-use link sent by mail. TokenHash is the SHA-256 of
// the value in the link; the value itself is never stored.
type AccountToken struct {
	Id        string
	UserId    string
	Purpose   AccountTokenPurpose
	TokenHash string
	ExpiresAt time.Time
	CreatedAt time.Time
}
