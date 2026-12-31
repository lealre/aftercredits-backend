// Package accounts turns an identity the provider has vouched for into an
// account in this application.
package accounts

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lealre/movies-backend/internal/models"
	"github.com/lealre/movies-backend/internal/oidcauth"
	"github.com/lealre/movies-backend/internal/store"
	"github.com/lealre/movies-backend/internal/validate"
)

var (
	// ErrEmailNotVerified: the provider has not confirmed this person's
	// address. Without that, matching an existing account by address would
	// let anyone claim it by registering its address at the provider.
	ErrEmailNotVerified = errors.New("confirm your email address with the sign-in provider first")
	ErrAccountDisabled  = errors.New("this account is disabled")
	ErrIdentityConflict = errors.New("this email already belongs to an account linked to a different sign-in")
	ErrNoIdentity       = errors.New("the sign-in provider did not identify the account")
)

var ErrorMap = map[error]int{
	ErrEmailNotVerified: http.StatusForbidden,
	ErrAccountDisabled:  http.StatusForbidden,
	ErrIdentityConflict: http.StatusConflict,
	ErrNoIdentity:       http.StatusBadRequest,
}

// ResolveIdentity returns the account for a provider identity, in this order:
//
//  1. the account already linked to the identity's subject;
//  2. an existing account with the same (provider-confirmed) address and no
//     link yet, which is linked now: this is how accounts that predate the
//     provider carry over, with everything they own;
//  3. a new ordinary account.
//
// The role is never taken from the provider. A new account is always an
// ordinary user, and an existing one keeps the role it has here.
func ResolveIdentity(db store.Store, ctx context.Context, id oidcauth.Identity) (models.User, error) {
	if id.Subject == "" {
		return models.User{}, ErrNoIdentity
	}

	// Nobody comes in on an address the provider has not confirmed, whichever
	// way they signed in there and even when the account is already known
	// here: the provider's own screens ask for the confirmation, and this
	// does not depend on them.
	if !id.EmailVerified {
		return models.User{}, ErrEmailNotVerified
	}

	user, err := db.GetUserByOidcSubject(ctx, id.Subject)
	if err == nil {
		return active(user)
	}
	if !errors.Is(err, store.ErrRecordNotFound) {
		return models.User{}, err
	}

	// From here on the address decides which account this is.
	if id.Email == "" {
		return models.User{}, ErrEmailNotVerified
	}

	existing, err := db.GetUserByEmail(ctx, id.Email)
	switch {
	case err == nil:
		if existing.OidcSubject != nil {
			return models.User{}, ErrIdentityConflict
		}
		if _, err := active(existing); err != nil {
			return models.User{}, err
		}
		if err := db.LinkUserOidcSubject(ctx, existing.Id, id.Subject); err != nil {
			if errors.Is(err, store.ErrRecordNotFound) || errors.Is(err, store.ErrDuplicatedRecord) {
				return models.User{}, ErrIdentityConflict
			}
			return models.User{}, err
		}
		existing.OidcSubject = &id.Subject
		return existing, nil
	case errors.Is(err, store.ErrRecordNotFound):
		return create(db, ctx, id)
	default:
		return models.User{}, err
	}
}

func active(user models.User) (models.User, error) {
	if !user.IsActive {
		return models.User{}, ErrAccountDisabled
	}
	return user, nil
}

func create(db store.Store, ctx context.Context, id oidcauth.Identity) (models.User, error) {
	now := time.Now()
	name := id.Name
	if validate.TooLong(name, validate.NameMax) || validate.HasControlChars(name) {
		name = ""
	}
	base := usernameBase(id)
	// A handful of attempts covers both "that name is taken" and the rare race
	// where two first sign-ins pick the same free name at the same moment.
	for attempt := 0; attempt < 6; attempt++ {
		username, err := freeUsername(db, ctx, base, attempt)
		if err != nil {
			return models.User{}, err
		}
		user := models.User{
			Id: uuid.NewString(), Name: name, Email: id.Email, Username: username,
			Role: models.RoleUser, IsActive: true, CreatedAt: now, UpdatedAt: now,
			OidcSubject: &id.Subject,
		}
		err = db.AddOidcUser(ctx, user)
		if err == nil {
			return user, nil
		}
		if !errors.Is(err, store.ErrDuplicatedRecord) {
			return models.User{}, err
		}
		// Either the username was taken in the meantime (try another), or a
		// concurrent request created this very account (use it).
		if existing, gerr := db.GetUserByOidcSubject(ctx, id.Subject); gerr == nil {
			return active(existing)
		}
		// Or the address was taken in the meantime by another identity: one
		// address is one account, so this sign-in is refused, not retried.
		if _, gerr := db.GetUserByEmail(ctx, id.Email); gerr == nil {
			return models.User{}, ErrIdentityConflict
		}
	}
	return models.User{}, fmt.Errorf("accounts: could not find a free username for a new account")
}

var notUsernameChar = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

// usernameBase derives a starting username from what the provider knows:
// its preferred username, else the part of the address before the @. The
// person can change it afterwards.
func usernameBase(id oidcauth.Identity) string {
	candidate := id.Username
	if candidate == "" || strings.Contains(candidate, "@") {
		candidate, _, _ = strings.Cut(firstNonEmpty(id.Username, id.Email), "@")
	}
	candidate = strings.Trim(notUsernameChar.ReplaceAllString(candidate, "-"), "-_")
	if len(candidate) > validate.UsernameMax-5 { // leave room for a numeric suffix
		candidate = candidate[:validate.UsernameMax-5]
	}
	if len(candidate) < validate.UsernameMin {
		candidate = "user"
	}
	return candidate
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func freeUsername(db store.Store, ctx context.Context, base string, attempt int) (string, error) {
	candidate := base
	if attempt > 0 {
		candidate = fmt.Sprintf("%s-%s", base, uuid.NewString()[:4])
	}
	taken, err := db.UsernameExists(ctx, candidate)
	if err != nil {
		return "", err
	}
	if taken {
		return fmt.Sprintf("%s-%s", base, uuid.NewString()[:4]), nil
	}
	return candidate, nil
}
