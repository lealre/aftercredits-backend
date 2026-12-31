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
	"io"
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
	// InternalURL, when set, is a private address of the same provider. The
	// server-to-server calls (metadata, token, keys) go there; the browser
	// still goes to Issuer. For a provider on the same private network, or
	// one whose public address this server cannot reach.
	InternalURL string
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
		InternalURL:  strings.TrimRight(strings.TrimSpace(os.Getenv("OIDC_INTERNAL_URL")), "/"),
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
	// IDToken is the verified token itself. It is not a credential for this
	// application; it is kept only to tell the provider which session to end
	// at sign-out.
	IDToken string
}

// Authenticator runs the flow for one provider.
type Authenticator struct {
	cfg Config

	// The provider's metadata and keys are fetched on first use, not at
	// start: the application must be able to boot, and serve everyone already
	// signed in, while the provider is briefly unreachable.
	mu       sync.Mutex
	provider *oidc.Provider
	// endSession is the provider's sign-out address, for the browser.
	endSession string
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
	p, endSession, err := a.fetch(ctx)
	if err != nil {
		return nil, fmt.Errorf("oidc: discover provider: %w", err)
	}
	a.provider, a.endSession = p, endSession
	return p, nil
}

// fetch reads the provider's metadata. With an InternalURL it is read from
// there, must still name Issuer as its issuer, and has its server-to-server
// addresses moved to the internal address; the ones the browser visits stay
// public.
func (a *Authenticator) fetch(ctx context.Context) (*oidc.Provider, string, error) {
	base := a.cfg.Issuer
	if a.cfg.InternalURL != "" {
		base = a.cfg.InternalURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/.well-known/openid-configuration", nil)
	if err != nil {
		return nil, "", err
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("metadata: HTTP %d", resp.StatusCode)
	}
	var meta struct {
		Issuer     string   `json:"issuer"`
		Auth       string   `json:"authorization_endpoint"`
		Token      string   `json:"token_endpoint"`
		JWKS       string   `json:"jwks_uri"`
		UserInfo   string   `json:"userinfo_endpoint"`
		EndSession string   `json:"end_session_endpoint"`
		Algorithms []string `json:"id_token_signing_alg_values_supported"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&meta); err != nil {
		return nil, "", fmt.Errorf("metadata: %w", err)
	}
	if strings.TrimRight(meta.Issuer, "/") != a.cfg.Issuer {
		return nil, "", fmt.Errorf("metadata names issuer %q, expected %q", meta.Issuer, a.cfg.Issuer)
	}
	inside := func(u string) string {
		if a.cfg.InternalURL != "" && strings.HasPrefix(u, a.cfg.Issuer+"/") {
			return a.cfg.InternalURL + strings.TrimPrefix(u, a.cfg.Issuer)
		}
		return u
	}
	pc := oidc.ProviderConfig{
		IssuerURL: meta.Issuer, AuthURL: meta.Auth, TokenURL: inside(meta.Token),
		JWKSURL: inside(meta.JWKS), UserInfoURL: inside(meta.UserInfo), Algorithms: meta.Algorithms,
	}
	return pc.NewProvider(ctx), meta.EndSession, nil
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
// registration page instead of its login page. With fresh true it is asked to
// show its login page even if it still has a session for this browser.
func (a *Authenticator) Start(ctx context.Context, signup, fresh bool) (string, Flow, error) {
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
	switch {
	case signup:
		opts = append(opts, oauth2.SetAuthURLParam("prompt", "create"))
	case fresh:
		opts = append(opts, oauth2.SetAuthURLParam("prompt", "login"))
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
		IDToken:       raw,
	}, nil
}

// LogoutURL is where to send the browser to end the provider's own session,
// returning to returnTo afterwards. idToken, when known, names the session to
// end, so the provider does not have to ask the person which one. Empty when
// the provider does not publish an end-session endpoint.
func (a *Authenticator) LogoutURL(ctx context.Context, returnTo, idToken string) string {
	if _, err := a.discover(ctx); err != nil || a.endSession == "" {
		return ""
	}
	var meta = struct{ EndSession string }{a.endSession}
	q := url.Values{"client_id": {a.cfg.ClientID}, "post_logout_redirect_uri": {returnTo}}
	if idToken != "" {
		q.Set("id_token_hint", idToken)
	}
	return meta.EndSession + "?" + q.Encode()
}

// ----- cookies -----

// Each attempt has its own cookie, named after its state, so that starting a
// second attempt (another tab, a double click) does not break the first.
const (
	flowCookiePrefix = "ac_signin_"
	maxOpenFlows     = 5
	sessionCookie    = "ac_idp"
	sessionCookieTTL = 30 * 24 * time.Hour
	refusedCookie    = "ac_refused"
	refusedCookieTTL = 30 * time.Minute
	maxIDTokenCookie = 3500 // browsers cap a cookie near 4096 bytes
)

func flowCookieName(state string) string {
	sum := sha256.Sum256([]byte(state))
	return flowCookiePrefix + base64.RawURLEncoding.EncodeToString(sum[:12])
}

func (a *Authenticator) cookie(name, value string, maxAge int) *http.Cookie {
	// Secure follows the scheme of the registered callback address: on for
	// https, off only for a plain-http development setup, where a Secure
	// cookie would never be sent back.
	// #nosec G124 -- HttpOnly and SameSite are fixed; Secure is on whenever the site is https
	return &http.Cookie{
		Name: name, Value: value, Path: a.cookiePath(),
		MaxAge: maxAge, HttpOnly: true, Secure: a.secure(), SameSite: http.SameSiteLaxMode,
	}
}

// cookiePath scopes this package's cookies to the callback's directory, as the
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
// navigation arriving from the provider's site. A browser holding too many
// unfinished attempts has them all dropped first, which bounds how many
// cookies one browser can accumulate.
func (a *Authenticator) SetFlowCookie(w http.ResponseWriter, r *http.Request, key []byte, flow Flow) {
	var open []string
	for _, c := range r.Cookies() {
		if strings.HasPrefix(c.Name, flowCookiePrefix) {
			open = append(open, c.Name)
		}
	}
	if len(open) >= maxOpenFlows {
		for _, name := range open {
			http.SetCookie(w, a.cookie(name, "", -1))
		}
	}
	payload, _ := json.Marshal(flow)
	value := base64.RawURLEncoding.EncodeToString(payload) + "." + sign(key, payload)
	http.SetCookie(w, a.cookie(flowCookieName(flow.State), value, int(flowTTL.Seconds())))
}

// ReadFlowCookie returns the flow SetFlowCookie stored for the attempt that
// state belongs to, and clears it: an attempt is used once.
func (a *Authenticator) ReadFlowCookie(w http.ResponseWriter, r *http.Request, key []byte, state string) (Flow, bool) {
	if state == "" {
		return Flow{}, false
	}
	name := flowCookieName(state)
	c, err := r.Cookie(name)
	if err != nil {
		return Flow{}, false
	}
	http.SetCookie(w, a.cookie(name, "", -1))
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

// RememberSession keeps the provider's ID token in the browser so sign-out can
// name the session to end. The cookie is sent only to this package's routes
// and is useless as a credential here: this application accepts an ID token
// only fresh from the provider, bound to an attempt's nonce.
func (a *Authenticator) RememberSession(w http.ResponseWriter, idToken string) {
	if idToken == "" || len(idToken) > maxIDTokenCookie {
		return
	}
	http.SetCookie(w, a.cookie(sessionCookie, idToken, int(sessionCookieTTL.Seconds())))
}

// ShowLoginNext notes, in this browser, that the next sign-in must open on the
// provider's login page. Two moments need it. After the application turned a
// sign-in away, the provider still holds that identity's session and would
// hand the same identity straight back. After a sign-out, the provider may
// hold another account's session and would silently enter it, which on a
// shared computer is somebody else's account.
func (a *Authenticator) ShowLoginNext(w http.ResponseWriter) {
	http.SetCookie(w, a.cookie(refusedCookie, "1", int(refusedCookieTTL.Seconds())))
}

// TakeShowLoginNext reports whether ShowLoginNext was called for this browser, and
// clears the note: it is good for one attempt.
func (a *Authenticator) TakeShowLoginNext(w http.ResponseWriter, r *http.Request) bool {
	if _, err := r.Cookie(refusedCookie); err != nil {
		return false
	}
	http.SetCookie(w, a.cookie(refusedCookie, "", -1))
	return true
}

// ForgetSession returns what RememberSession stored, if anything, and clears it.
func (a *Authenticator) ForgetSession(w http.ResponseWriter, r *http.Request) string {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return ""
	}
	http.SetCookie(w, a.cookie(sessionCookie, "", -1))
	return c.Value
}
