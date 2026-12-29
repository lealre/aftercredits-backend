// Package accounts holds the self-service account flows: signing up,
// confirming an email address, and resetting a forgotten password.
//
// Two rules run through all of it:
//
//   - A response never says whether an email address has an account. Signing up
//     with a known address, asking for a reset, and asking for another
//     confirmation mail all answer the same whether or not the address exists.
//   - A mailed link is single-use, expires, and is stored only as a hash.
package accounts

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lealre/movies-backend/internal/config"
	"github.com/lealre/movies-backend/internal/mail"
	"github.com/lealre/movies-backend/internal/models"
	"github.com/lealre/movies-backend/internal/services/users"
	"github.com/lealre/movies-backend/internal/store"
)

const (
	verifyEmailTTL   = 24 * time.Hour
	resetPasswordTTL = time.Hour

	// A user may be sent at most this many links of one kind per window.
	// Past it the request is accepted and nothing is sent, so the limit can
	// be neither observed nor used to mail-bomb an address.
	maxTokensPerWindow = 3
	tokenWindow        = time.Hour

	// A mail is sent after the response, so its duration cannot reveal
	// whether the address had an account. This bounds that background send.
	sendTimeout = 15 * time.Second
)

// NormalizeEmail is the one place an address is canonicalised before it is
// stored or looked up.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// newToken returns a 256-bit random value, URL-safe.
func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// issue stores a fresh token for the user and returns its plain value, or ""
// when the user has reached the send limit.
func issue(db store.Store, ctx context.Context, userId string, purpose models.AccountTokenPurpose, ttl time.Duration) (string, error) {
	now := time.Now()
	sent, err := db.CountAccountTokensSince(ctx, userId, purpose, now.Add(-tokenWindow))
	if err != nil {
		return "", err
	}
	if sent >= maxTokensPerWindow {
		return "", nil
	}
	token, err := newToken()
	if err != nil {
		return "", err
	}
	err = db.ReplaceAccountToken(ctx, models.AccountToken{
		Id:        uuid.NewString(),
		UserId:    userId,
		Purpose:   purpose,
		TokenHash: hashToken(token),
		ExpiresAt: now.Add(ttl),
		CreatedAt: now,
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

// sendAsync delivers msg after the caller has returned. A failed delivery is
// logged and not retried: the user can ask for another link.
func sendAsync(mailer mail.Sender, msg mail.Message, kind string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
		defer cancel()
		if err := mailer.Send(ctx, msg); err != nil {
			slog.Error("failed to send account mail", "kind", kind, "err", err)
		}
	}()
}

func link(path, token string) string {
	return config.AppBaseURL() + path + "?token=" + url.QueryEscape(token)
}

func sendConfirmation(db store.Store, mailer mail.Sender, ctx context.Context, user models.User) error {
	token, err := issue(db, ctx, user.Id, models.TokenVerifyEmail, verifyEmailTTL)
	if err != nil || token == "" {
		return err
	}
	sendAsync(mailer, mail.ConfirmEmail(user.Email, link("/confirm-email", token)), "confirm_email")
	return nil
}

// SignUp creates an unconfirmed account and mails its confirmation link.
//
// A taken username is reported, because a username is visible to other members
// anyway and the person needs to pick another. A known email address is NOT
// reported: the call succeeds and creates nothing, so sign-up cannot be used to
// test which addresses have accounts.
func SignUp(db store.Store, mailer mail.Sender, ctx context.Context, req SignupRequest) error {
	if !config.SignupEnabled() {
		return ErrSignupClosed
	}
	req.Username = strings.TrimSpace(req.Username)
	req.Name = strings.TrimSpace(req.Name)
	req.Email = NormalizeEmail(req.Email)
	if req.Username == "" || req.Email == "" || req.Password == "" {
		return ErrMissingFields
	}

	taken, err := db.UsernameExists(ctx, req.Username)
	if err != nil {
		return err
	}
	if taken {
		// Still validate first so a malformed request is a 400, not a 409.
		if verr := users.ValidateNewUser(users.NewUserRequest(req)); verr != nil {
			return verr
		}
		return ErrUsernameTaken
	}

	if _, err := db.GetUserByEmail(ctx, req.Email); err == nil {
		if verr := users.ValidateNewUser(users.NewUserRequest(req)); verr != nil {
			return verr
		}
		return nil
	} else if !errors.Is(err, store.ErrRecordNotFound) {
		return err
	}

	created, err := users.AddUnverifiedUser(db, ctx, users.NewUserRequest(req))
	if err != nil {
		if errors.Is(err, users.ErrCredentialsAlreadyExists) {
			// Lost a race with an identical sign-up. Same answer as above.
			return nil
		}
		return err
	}
	return sendConfirmation(db, mailer, ctx, created)
}

// VerifyEmail confirms the address the token was mailed to.
func VerifyEmail(db store.Store, ctx context.Context, token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return ErrTokenRequired
	}
	userId, err := db.ConsumeAccountToken(ctx, hashToken(token), models.TokenVerifyEmail)
	if err != nil {
		if errors.Is(err, store.ErrRecordNotFound) {
			return ErrInvalidToken
		}
		return err
	}
	return db.MarkUserEmailVerified(ctx, userId)
}

// ResendConfirmation mails a new confirmation link if the address belongs to
// an unconfirmed account, and does nothing otherwise. It reports only
// infrastructure failures.
func ResendConfirmation(db store.Store, mailer mail.Sender, ctx context.Context, email string) error {
	email = NormalizeEmail(email)
	if email == "" {
		return ErrEmailRequired
	}
	user, err := db.GetUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, store.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	if user.EmailVerifiedAt != nil || !user.IsActive {
		return nil
	}
	return sendConfirmation(db, mailer, ctx, user)
}

// ForgotPassword mails a reset link if the address belongs to an active
// account, and does nothing otherwise. It reports only infrastructure
// failures.
func ForgotPassword(db store.Store, mailer mail.Sender, ctx context.Context, email string) error {
	email = NormalizeEmail(email)
	if email == "" {
		return ErrEmailRequired
	}
	user, err := db.GetUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, store.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	if !user.IsActive {
		return nil
	}
	token, err := issue(db, ctx, user.Id, models.TokenResetPassword, resetPasswordTTL)
	if err != nil || token == "" {
		return err
	}
	sendAsync(mailer, mail.PasswordReset(user.Email, link("/reset-password", token)), "password_reset")
	return nil
}

// ResetPassword sets a new password using a mailed token. The password is
// validated before the token is consumed, so a rejected password does not burn
// the link. Storing the new hash also invalidates every session the account
// had, and — because the link proves control of the mailbox — confirms the
// address if it was not confirmed yet.
func ResetPassword(db store.Store, ctx context.Context, req ResetPasswordRequest) error {
	token := strings.TrimSpace(req.Token)
	if token == "" {
		return ErrTokenRequired
	}
	if err := users.ValidatePassword(req.NewPassword); err != nil {
		return err
	}
	userId, err := db.ConsumeAccountToken(ctx, hashToken(token), models.TokenResetPassword)
	if err != nil {
		if errors.Is(err, store.ErrRecordNotFound) {
			return ErrInvalidToken
		}
		return err
	}
	if err := users.SetPassword(db, ctx, userId, req.NewPassword); err != nil {
		return err
	}
	return db.MarkUserEmailVerified(ctx, userId)
}

// CheckCanLogIn refuses an account whose address is not confirmed. An account
// with no address at all (created by an administrator before addresses were
// required) has nothing to confirm and is let through.
func CheckCanLogIn(user models.User) error {
	if user.Email != "" && user.EmailVerifiedAt == nil {
		return ErrEmailNotVerified
	}
	return nil
}
