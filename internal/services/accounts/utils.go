package accounts

import (
	"errors"
	"net/http"
)

var (
	ErrSignupClosed     = errors.New("sign-up is not open")
	ErrMissingFields    = errors.New("username, email and password are required")
	ErrUsernameTaken    = errors.New("username is already taken")
	ErrInvalidToken     = errors.New("this link is invalid or has expired")
	ErrEmailRequired    = errors.New("email is required")
	ErrTokenRequired    = errors.New("token is required")
	ErrEmailNotVerified = errors.New("confirm your email address before logging in")
)

var ErrorMap = map[error]int{
	ErrSignupClosed:     http.StatusForbidden,
	ErrMissingFields:    http.StatusBadRequest,
	ErrUsernameTaken:    http.StatusConflict,
	ErrInvalidToken:     http.StatusBadRequest,
	ErrEmailRequired:    http.StatusBadRequest,
	ErrTokenRequired:    http.StatusBadRequest,
	ErrEmailNotVerified: http.StatusForbidden,
}

type SignupRequest struct {
	Username string `json:"username"`
	Name     string `json:"name"`
	Email    string `json:"email"`
	Password string `json:"password"`
}

type EmailRequest struct {
	Email string `json:"email"`
}

type TokenRequest struct {
	Token string `json:"token"`
}

type ResetPasswordRequest struct {
	Token       string `json:"token"`
	NewPassword string `json:"newPassword"`
}
