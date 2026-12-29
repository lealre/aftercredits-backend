// Package oidcauth signs people in through an external OpenID Connect
// provider using the authorization-code flow with PKCE.
//
// The provider owns everything about proving who someone is: passwords,
// sign-up, address confirmation, password reset, social sign-in, second
// factors. This package only starts the flow, checks what comes back, and
// hands the caller a verified Identity.
package oidcauth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// Config is what the application needs to know about its provider.
type Config struct {
	Issuer       string // e.g. https://auth.example.com
	ClientID     string
	ClientSecret string
	// RedirectURL is where the provider sends the browser back, exactly as
	// registered with the provider.
	RedirectURL string
	// ExtraScopes are added to "openid profile email". A provider that hosts
	// several organizations may need one to pick the organization.
	ExtraScopes []string
}

// ErrNotConfigured is returned by FromEnv when some, but not all, of the
// settings are present.
var ErrNotConfigured = errors.New("oidc: OIDC_ISSUER is set but OIDC_CLIENT_ID, OIDC_CLIENT_SECRET or OIDC_REDIRECT_URL is missing")

// FromEnv reads the provider settings. It returns (nil, nil) when OIDC_ISSUER
// is unset: sign-in through a provider is simply off, and the application
// keeps its own password login.
func FromEnv() (*Config, error) {
	issuer := strings.TrimSpace(os.Getenv("OIDC_ISSUER"))
	if issuer == "" {
		return nil, nil
	}
	cfg := &Config{
		Issuer:       strings.TrimRight(issuer, "/"),
		ClientID:     strings.TrimSpace(os.Getenv("OIDC_CLIENT_ID")),
		ClientSecret: os.Getenv("OIDC_CLIENT_SECRET"),
		RedirectURL:  strings.TrimSpace(os.Getenv("OIDC_REDIRECT_URL")),
		ExtraScopes:  strings.Fields(os.Getenv("OIDC_EXTRA_SCOPES")),
	}
	if cfg.ClientID == "" || cfg.ClientSecret == "" || cfg.RedirectURL == "" {
		return nil, ErrNotConfigured
	}
	return cfg, nil
}

// Identity is a person the provider has vouched for.
type Identity struct {
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
	Username      string // the provider's preferred_username, may be empty
}

// Authenticator runs the flow for one provider.
type Authenticator struct {
	cfg Config

	// The provider's metadata and keys are fetched on first use, not at
	// start: the application must be able to boot, and serve everyone already
	// signed in, while the provider is briefly unreachable.
	mu       sync.Mutex
	provider *oidc.Provider
}

func New(cfg Config) *Authenticator {
	return &Authenticator{cfg: cfg}
}

func (a *Authenticator) discover(ctx context.Context) (*oidc.Provider, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.provider != nil {
		return a.provider, nil
	}
	p, err := oidc.NewProvider(ctx, a.cfg.Issuer)
	if err != nil {
		return nil, fmt.Errorf("oidc: discover provider: %w", err)
	}
	a.provider = p
	return p, nil
}

func (a *Authenticator) oauth(p *oidc.Provider) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     a.cfg.ClientID,
		ClientSecret: a.cfg.ClientSecret,
		Endpoint:     p.Endpoint(),
		RedirectURL:  a.cfg.RedirectURL,
		Scopes:       append([]string{oidc.ScopeOpenID, "profile", "email"}, a.cfg.ExtraScopes...),
	}
}

// Flow is the per-attempt secret state: it travels to the browser in a signed
// cookie and comes back with the callback.
type Flow struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Expires  int64  `json:"e"`
}

const flowTTL = 10 * time.Minute

func random() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err) // the OS random source failing is not recoverable
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// Start begins an attempt. It returns the address to send the browser to and
// the Flow to remember. With signup true the provider is asked to open on its
// registration page instead of its login page.
func (a *Authenticator) Start(ctx context.Context, signup bool) (string, Flow, error) {
	p, err := a.discover(ctx)
	if err != nil {
		return "", Flow{}, err
	}
	flow := Flow{
		State:    random(),
		Nonce:    random(),
		Verifier: oauth2.GenerateVerifier(),
		Expires:  time.Now().Add(flowTTL).Unix(),
	}
	opts := []oauth2.AuthCodeOption{oidc.Nonce(flow.Nonce), oauth2.S256ChallengeOption(flow.Verifier)}
	if signup {
		opts = append(opts, oauth2.SetAuthURLParam("prompt", "create"))
	}
	return a.oauth(p).AuthCodeURL(flow.State, opts...), flow, nil
}

// Errors Finish can return. They are deliberately coarse: the caller shows one
// generic failure, and the detail goes to the log.
var (
	ErrStateMismatch = errors.New("oidc: state does not match this browser's attempt")
	ErrFlowExpired   = errors.New("oidc: the sign-in attempt took too long")
	ErrBadToken      = errors.New("oidc: the provider's answer could not be verified")
)

// Finish completes an attempt: it checks state, trades the code for tokens
// (proving possession of the PKCE verifier), and verifies the ID token's
// signature, issuer, audience, expiry and nonce.
func (a *Authenticator) Finish(ctx context.Context, flow Flow, state, code string) (Identity, error) {
	if time.Now().Unix() > flow.Expires {
		return Identity{}, ErrFlowExpired
	}
	if state == "" || !hmac.Equal([]byte(state), []byte(flow.State)) {
		return Identity{}, ErrStateMismatch
	}
	p, err := a.discover(ctx)
	if err != nil {
		return Identity{}, err
	}
	tok, err := a.oauth(p).Exchange(ctx, code, oauth2.VerifierOption(flow.Verifier))
	if err != nil {
		return Identity{}, fmt.Errorf("%w: code exchange: %v", ErrBadToken, err)
	}
	raw, ok := tok.Extra("id_token").(string)
	if !ok || raw == "" {
		return Identity{}, fmt.Errorf("%w: no id_token in the answer", ErrBadToken)
	}
	idToken, err := p.Verifier(&oidc.Config{ClientID: a.cfg.ClientID}).Verify(ctx, raw)
	if err != nil {
		return Identity{}, fmt.Errorf("%w: %v", ErrBadToken, err)
	}
	if !hmac.Equal([]byte(idToken.Nonce), []byte(flow.Nonce)) {
		return Identity{}, fmt.Errorf("%w: nonce mismatch", ErrBadToken)
	}
	var claims struct {
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
		Name          string `json:"name"`
		Username      string `json:"preferred_username"`
	}
	if err := idToken.Claims(&claims); err != nil {
		return Identity{}, fmt.Errorf("%w: claims: %v", ErrBadToken, err)
	}
	return Identity{
		Subject:       idToken.Subject,
		Email:         strings.ToLower(strings.TrimSpace(claims.Email)),
		EmailVerified: claims.EmailVerified,
		Name:          strings.TrimSpace(claims.Name),
		Username:      strings.TrimSpace(claims.Username),
	}, nil
}

// LogoutURL is where to send the browser to end the provider's own session,
// returning to returnTo afterwards. Empty when the provider does not publish
// an end-session endpoint.
func (a *Authenticator) LogoutURL(ctx context.Context, returnTo string) string {
	p, err := a.discover(ctx)
	if err != nil {
		return ""
	}
	var meta struct {
		EndSession string `json:"end_session_endpoint"`
	}
	if err := p.Claims(&meta); err != nil || meta.EndSession == "" {
		return ""
	}
	q := url.Values{"client_id": {a.cfg.ClientID}, "post_logout_redirect_uri": {returnTo}}
	return meta.EndSession + "?" + q.Encode()
}

// ----- the flow cookie -----

const cookieName = "ac_signin"

// CookiePath scopes the flow cookie to the callback's directory, as the
// browser sees it, so it is sent nowhere else.
func (a *Authenticator) cookiePath() string {
	u, err := url.Parse(a.cfg.RedirectURL)
	if err != nil || u.Path == "" {
		return "/"
	}
	if i := strings.LastIndex(u.Path, "/"); i > 0 {
		return u.Path[:i]
	}
	return "/"
}

func (a *Authenticator) secure() bool { return strings.HasPrefix(a.cfg.RedirectURL, "https://") }

func sign(key, payload []byte) string {
	m := hmac.New(sha256.New, key)
	m.Write(payload)
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// SetFlowCookie stores flow in the browser, signed with key so it cannot be
// forged or altered. Lax is required, not Strict: the callback is a top-level
// navigation arriving from the provider's site.
func (a *Authenticator) SetFlowCookie(w http.ResponseWriter, key []byte, flow Flow) {
	payload, _ := json.Marshal(flow)
	value := base64.RawURLEncoding.EncodeToString(payload) + "." + sign(key, payload)
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: value, Path: a.cookiePath(),
		MaxAge: int(flowTTL.Seconds()), HttpOnly: true, Secure: a.secure(), SameSite: http.SameSiteLaxMode,
	})
}

// ReadFlowCookie returns the flow stored by SetFlowCookie and clears it: an
// attempt is used once.
func (a *Authenticator) ReadFlowCookie(w http.ResponseWriter, r *http.Request, key []byte) (Flow, bool) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: "", Path: a.cookiePath(),
		MaxAge: -1, HttpOnly: true, Secure: a.secure(), SameSite: http.SameSiteLaxMode,
	})
	c, err := r.Cookie(cookieName)
	if err != nil {
		return Flow{}, false
	}
	encoded, mac, ok := strings.Cut(c.Value, ".")
	if !ok {
		return Flow{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || !hmac.Equal([]byte(mac), []byte(sign(key, payload))) {
		return Flow{}, false
	}
	var flow Flow
	if err := json.Unmarshal(payload, &flow); err != nil {
		return Flow{}, false
	}
	return flow, true
}
