// Package invites lets a group's owner invite people by email, and lets the
// person who received the email join.
//
// The link in the email carries a random secret. Opening it shows what the
// invitation is; nothing changes until a signed-in account whose address is
// the invited one accepts. Mail readers and scanners open links on their own,
// so opening must never be the same as accepting.
package invites

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	netmail "net/mail"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lealre/movies-backend/internal/config"
	"github.com/lealre/movies-backend/internal/mail"
	"github.com/lealre/movies-backend/internal/models"
	"github.com/lealre/movies-backend/internal/store"
	"github.com/lealre/movies-backend/internal/validate"
)

// Lifetime is how long an invitation can be accepted. The email says so.
const Lifetime = 7 * 24 * time.Hour

var (
	ErrGroupNotFound     = errors.New("group not found")
	ErrNotOwner          = errors.New("only the group owner can manage invitations")
	ErrInvalidEmail      = errors.New("enter a valid email address")
	ErrOwnAddress        = errors.New("that is your own address")
	ErrTooManyPending    = errors.New("this group has too many open invitations; cancel one first")
	ErrCooldown          = errors.New("an invitation was sent to this address a short while ago; try again later")
	ErrRecipientLimit    = errors.New("this address has been sent too many invitations recently; try again later")
	ErrSenderLimit       = errors.New("you have sent too many invitations today; try again tomorrow")
	ErrGlobalLimit       = errors.New("invitations are paused for today; try again tomorrow")
	ErrMailFailed        = errors.New("the invitation could not be sent; try again")
	ErrInviteNotFound    = errors.New("invitation not found")
	ErrInviteExpired     = errors.New("this invitation has expired; ask for a new one")
	ErrInviteUsed        = errors.New("this invitation has already been used")
	ErrInviteRevoked     = errors.New("this invitation was cancelled")
	ErrWrongAccount      = errors.New("this invitation was sent to a different email address; sign in with that address to accept it")
	ErrAddressUnverified = errors.New("confirm your email address before accepting an invitation")
)

var ErrorMap = map[error]int{
	ErrGroupNotFound:     http.StatusNotFound,
	ErrNotOwner:          http.StatusForbidden,
	ErrInvalidEmail:      http.StatusBadRequest,
	ErrOwnAddress:        http.StatusBadRequest,
	ErrTooManyPending:    http.StatusTooManyRequests,
	ErrCooldown:          http.StatusTooManyRequests,
	ErrRecipientLimit:    http.StatusTooManyRequests,
	ErrSenderLimit:       http.StatusTooManyRequests,
	ErrGlobalLimit:       http.StatusTooManyRequests,
	ErrMailFailed:        http.StatusBadGateway,
	ErrInviteNotFound:    http.StatusNotFound,
	ErrInviteExpired:     http.StatusGone,
	ErrInviteUsed:        http.StatusGone,
	ErrInviteRevoked:     http.StatusGone,
	ErrWrongAccount:      http.StatusForbidden,
	ErrAddressUnverified: http.StatusForbidden,
}

// Invite is an open invitation as its group's owner sees it.
type Invite struct {
	Id         string    `json:"id"`
	Email      string    `json:"email"`
	CreatedAt  time.Time `json:"createdAt"`
	LastSentAt time.Time `json:"lastSentAt"`
	ExpiresAt  time.Time `json:"expiresAt"`
	Expired    bool      `json:"expired"`
}

// Preview is what the holder of an invitation link is shown before deciding.
type Preview struct {
	GroupName string `json:"groupName"`
	InvitedBy string `json:"invitedBy"`
	// Email is the invited address with most of it hidden: enough for its
	// owner to recognise which account to use, not enough to harvest.
	Email string `json:"email"`
	// Status is pending, expired, accepted or revoked.
	Status    string    `json:"status"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// Accepted is the answer to a successful acceptance.
type Accepted struct {
	GroupId   string `json:"groupId"`
	GroupName string `json:"groupName"`
}

// Mailer is everything sending an invitation needs besides the database.
type Mailer struct {
	Sender mail.Sender
	// AppBaseURL is the public address of the web app, no trailing slash.
	AppBaseURL string
}

func limits() models.InviteSendLimits {
	return models.InviteSendLimits{
		Cooldown:          time.Duration(config.InviteCooldownMinutes()) * time.Minute,
		RecipientPerDay:   config.InviteRecipientPerDay(),
		RecipientPerMonth: config.InviteRecipientPerMonth(),
		SenderPerDay:      config.InviteSenderPerDay(),
		GlobalPerDay:      config.InviteGlobalPerDay(),
	}
}

// NormalizeEmail returns the address trimmed and lower-cased, or false when
// it is not a plain single address.
func NormalizeEmail(raw string) (string, bool) {
	email := strings.ToLower(strings.TrimSpace(raw))
	if email == "" || validate.TooLong(email, validate.EmailMax) || validate.HasControlChars(email) {
		return "", false
	}
	parsed, err := netmail.ParseAddress(email)
	if err != nil || parsed.Address != email {
		return "", false
	}
	local, domain, ok := strings.Cut(email, "@")
	if !ok || local == "" || !strings.Contains(domain, ".") || strings.ContainsAny(email, " \t\r\n,;<>\"") {
		return "", false
	}
	return email, true
}

// EmailKey reduces a normalised address to the mailbox it delivers to, so
// that the spellings of one mailbox share one count: the "+tag" suffix is
// dropped everywhere, and for Gmail the dots are too. Limits count by this;
// the invitation itself keeps the address as typed.
func EmailKey(email string) string {
	local, domain, _ := strings.Cut(email, "@")
	if i := strings.IndexByte(local, '+'); i >= 0 {
		local = local[:i]
	}
	if domain == "googlemail.com" {
		domain = "gmail.com"
	}
	if domain == "gmail.com" {
		local = strings.ReplaceAll(local, ".", "")
	}
	return local + "@" + domain
}

func newToken() (token, hash string, err error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	token = base64.RawURLEncoding.EncodeToString(raw)
	return token, HashToken(token), nil
}

// HashToken is how a link's secret is stored and looked up.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func ownedGroup(db store.Store, ctx context.Context, groupId, userId string) (models.Group, error) {
	group, err := db.GetGroupById(ctx, groupId, userId)
	if err != nil {
		if errors.Is(err, store.ErrRecordNotFound) {
			return models.Group{}, ErrGroupNotFound
		}
		return models.Group{}, err
	}
	if group.OwnerId != userId {
		return models.Group{}, ErrNotOwner
	}
	return group, nil
}

func toInvite(i models.GroupInvite) Invite {
	return Invite{
		Id: i.Id, Email: i.Email, CreatedAt: i.CreatedAt, LastSentAt: i.LastSentAt,
		ExpiresAt: i.ExpiresAt, Expired: !time.Now().Before(i.ExpiresAt),
	}
}

// Send invites an address to a group the caller owns, or sends the open
// invitation for that address again with a fresh link.
//
// The answer is the same whether or not the address has an account here, and
// whether or not its owner has asked for no more invitations: an owner must
// not be able to use this to learn either.
func Send(db store.Store, ctx context.Context, m Mailer, groupId string, owner models.User, rawEmail string) (Invite, error) {
	email, ok := NormalizeEmail(rawEmail)
	if !ok {
		return Invite{}, ErrInvalidEmail
	}
	group, err := ownedGroup(db, ctx, groupId, owner.Id)
	if err != nil {
		return Invite{}, err
	}
	key := EmailKey(email)
	if owner.Email != "" && EmailKey(strings.ToLower(owner.Email)) == key {
		return Invite{}, ErrOwnAddress
	}

	open, err := db.ListPendingInvites(ctx, groupId)
	if err != nil {
		return Invite{}, err
	}
	live, already := 0, false
	for _, i := range open {
		if i.EmailKey == key {
			already = true
		} else if time.Now().Before(i.ExpiresAt) {
			live++
		}
	}
	if !already && live >= config.MaxPendingInvitesPerGroup() {
		return Invite{}, ErrTooManyPending
	}

	optedOut := false
	sendId, err := db.ReserveInviteSend(ctx, models.InviteSend{InviterId: owner.Id, GroupId: groupId, EmailKey: key}, limits())
	switch {
	case err == nil:
	case errors.Is(err, store.ErrInviteOptedOut):
		optedOut = true
	case errors.Is(err, store.ErrInviteCooldown):
		return Invite{}, ErrCooldown
	case errors.Is(err, store.ErrInviteRecipientLimit):
		return Invite{}, ErrRecipientLimit
	case errors.Is(err, store.ErrInviteSenderLimit):
		return Invite{}, ErrSenderLimit
	case errors.Is(err, store.ErrInviteGlobalLimit):
		return Invite{}, ErrGlobalLimit
	default:
		return Invite{}, err
	}
	release := func() {
		if !optedOut {
			// Detached from the request: a cancelled request must still give
			// the allowance back.
			_ = db.ReleaseInviteSend(context.WithoutCancel(ctx), sendId)
		}
	}

	token, hash, err := newToken()
	if err != nil {
		release()
		return Invite{}, err
	}
	invite, err := db.UpsertPendingInvite(ctx, models.NewInvite{
		Id: uuid.NewString(), GroupId: groupId, InviterId: owner.Id, Email: email, EmailKey: key,
		TokenHash: hash, ExpiresAt: time.Now().Add(Lifetime),
	})
	if err != nil {
		release()
		return Invite{}, err
	}
	if optedOut {
		return toInvite(invite), nil
	}

	// The secret travels in the fragment, which browsers do not send to a
	// server: it stays out of access logs on the way in.
	link := m.AppBaseURL + "/invite#t=" + url.QueryEscape(token)
	msg := mail.GroupInvite(email, owner.Username, group.Name, link, link+"&stop=1")
	if err := m.Sender.Send(ctx, msg); err != nil {
		release()
		return Invite{}, errors.Join(ErrMailFailed, err)
	}
	return toInvite(invite), nil
}

// Resend sends an open invitation again. The previous link stops working.
func Resend(db store.Store, ctx context.Context, m Mailer, groupId, inviteId string, owner models.User) (Invite, error) {
	if _, err := ownedGroup(db, ctx, groupId, owner.Id); err != nil {
		return Invite{}, err
	}
	invite, err := db.GetInviteForGroup(ctx, inviteId, groupId)
	if err != nil {
		if errors.Is(err, store.ErrRecordNotFound) {
			return Invite{}, ErrInviteNotFound
		}
		return Invite{}, err
	}
	if invite.Status != models.InvitePending {
		return Invite{}, ErrInviteNotFound
	}
	return Send(db, ctx, m, groupId, owner, invite.Email)
}

// List returns the group's open invitations, newest first.
func List(db store.Store, ctx context.Context, groupId, ownerId string) ([]Invite, error) {
	if _, err := ownedGroup(db, ctx, groupId, ownerId); err != nil {
		return nil, err
	}
	rows, err := db.ListPendingInvites(ctx, groupId)
	if err != nil {
		return nil, err
	}
	out := make([]Invite, 0, len(rows))
	for _, r := range rows {
		out = append(out, toInvite(r))
	}
	return out, nil
}

// Revoke cancels an open invitation; its link stops working.
func Revoke(db store.Store, ctx context.Context, groupId, inviteId, ownerId string) error {
	if _, err := ownedGroup(db, ctx, groupId, ownerId); err != nil {
		return err
	}
	if err := db.RevokeInvite(ctx, inviteId, groupId); err != nil {
		if errors.Is(err, store.ErrRecordNotFound) {
			return ErrInviteNotFound
		}
		return err
	}
	return nil
}

func byToken(db store.Store, ctx context.Context, token string) (models.GroupInvite, error) {
	// Longer than any token this package issues: not worth a query.
	if token == "" || len(token) > 128 {
		return models.GroupInvite{}, ErrInviteNotFound
	}
	invite, err := db.GetInviteByTokenHash(ctx, HashToken(token))
	if err != nil {
		if errors.Is(err, store.ErrRecordNotFound) {
			return models.GroupInvite{}, ErrInviteNotFound
		}
		return models.GroupInvite{}, err
	}
	return invite, nil
}

func status(i models.GroupInvite) string {
	switch {
	case i.Status == models.InviteAccepted:
		return "accepted"
	case i.Status == models.InviteRevoked || i.GroupDeleted:
		return "revoked"
	case !time.Now().Before(i.ExpiresAt):
		return "expired"
	default:
		return "pending"
	}
}

// maskEmail hides most of an address: "renata@example.com" -> "r•••@example.com".
func maskEmail(email string) string {
	local, domain, ok := strings.Cut(email, "@")
	if !ok || local == "" {
		return ""
	}
	first := []rune(local)[0]
	return string(first) + "•••@" + domain
}

// Look describes the invitation behind a link. It changes nothing.
func Look(db store.Store, ctx context.Context, token string) (Preview, error) {
	invite, err := byToken(db, ctx, token)
	if err != nil {
		return Preview{}, err
	}
	p := Preview{Email: maskEmail(invite.Email), Status: status(invite), ExpiresAt: invite.ExpiresAt}
	// The names are shown only while the invitation is open: a link that is
	// used up or cancelled says so and nothing more.
	if p.Status == "pending" {
		p.GroupName, p.InvitedBy = invite.GroupName, invite.InviterUsername
	}
	return p, nil
}

// Accept makes user a member of the invitation's group. requireVerified is
// set when accounts come from the identity provider: then only an account
// whose address the provider has confirmed may accept.
func Accept(db store.Store, ctx context.Context, token string, user models.User, requireVerified bool) (Accepted, error) {
	invite, err := byToken(db, ctx, token)
	if err != nil {
		return Accepted{}, err
	}
	switch status(invite) {
	case "accepted":
		return Accepted{}, ErrInviteUsed
	case "revoked":
		return Accepted{}, ErrInviteRevoked
	case "expired":
		return Accepted{}, ErrInviteExpired
	}
	if strings.ToLower(strings.TrimSpace(user.Email)) != invite.Email {
		return Accepted{}, ErrWrongAccount
	}
	if requireVerified && user.OidcSubject == nil {
		return Accepted{}, ErrAddressUnverified
	}
	groupId, err := db.AcceptInvite(ctx, invite.Id, user.Id)
	if err != nil {
		if errors.Is(err, store.ErrRecordNotFound) {
			// Lost a race with another acceptance, a cancellation or the clock.
			return Accepted{}, ErrInviteUsed
		}
		return Accepted{}, err
	}
	return Accepted{GroupId: groupId, GroupName: invite.GroupName}, nil
}

// Stop records that the mailbox behind a link wants no more invitations, and
// cancels the ones waiting for it. Holding the link is the proof of owning
// the mailbox, so no account is needed.
func Stop(db store.Store, ctx context.Context, token string) error {
	invite, err := byToken(db, ctx, token)
	if err != nil {
		return err
	}
	return db.OptOutOfInvites(ctx, invite.EmailKey)
}
