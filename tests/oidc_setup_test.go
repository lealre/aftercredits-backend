package tests

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/lealre/movies-backend/internal/auth"
	"github.com/lealre/movies-backend/internal/metrics"
	"github.com/lealre/movies-backend/internal/oidcauth"
	"github.com/lealre/movies-backend/internal/server"
	"github.com/stretchr/testify/require"
)

const (
	oidcClientID     = "aftercredits-web"
	oidcClientSecret = "test-client-secret"
	oidcAppBase      = "http://app.test"
)

// person is what the fake provider knows about someone signing in.
type person struct {
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
	Username      string
}

type pendingCode struct {
	who       person
	nonce     string
	challenge string
}

// fakeProvider is a minimal OpenID Connect provider: discovery, keys and a
// token endpoint that enforces the client secret and PKCE. The "authorize"
// step, which a real provider does in the browser, is the approve method.
type fakeProvider struct {
	srv   *httptest.Server
	key   *rsa.PrivateKey
	mu    sync.Mutex
	codes map[string]pendingCode

	// Knobs a test turns to make the provider misbehave.
	signWith      *rsa.PrivateKey // sign ID tokens with a key the provider does not publish
	audience      string          // put a different audience in the ID token
	overrideNonce string          // put a different nonce in the ID token
}

func newFakeProvider(t *testing.T) *fakeProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	p := &fakeProvider{key: key, codes: map[string]pendingCode{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                p.srv.URL,
			"authorization_endpoint":                p.srv.URL + "/authorize",
			"token_endpoint":                        p.srv.URL + "/token",
			"jwks_uri":                              p.srv.URL + "/keys",
			"end_session_endpoint":                  p.srv.URL + "/end_session",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("GET /keys", func(w http.ResponseWriter, _ *http.Request) {
		pub := p.key.PublicKey
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "k1",
			"n": base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
		}}})
	})
	mux.HandleFunc("POST /token", p.token)
	p.srv = httptest.NewServer(mux)
	t.Cleanup(p.srv.Close)
	return p
}

func (p *fakeProvider) token(w http.ResponseWriter, r *http.Request) {
	id, secret, ok := r.BasicAuth()
	if !ok || id != oidcClientID || secret != oidcClientSecret {
		http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
		return
	}
	_ = r.ParseForm()
	p.mu.Lock()
	pending, found := p.codes[r.Form.Get("code")]
	delete(p.codes, r.Form.Get("code"))
	p.mu.Unlock()
	sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
	if !found || base64.RawURLEncoding.EncodeToString(sum[:]) != pending.challenge {
		http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
		return
	}
	aud, nonce, key := oidcClientID, pending.nonce, p.key
	if p.audience != "" {
		aud = p.audience
	}
	if p.overrideNonce != "" {
		nonce = p.overrideNonce
	}
	if p.signWith != nil {
		key = p.signWith
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": p.srv.URL, "aud": aud, "sub": pending.who.Subject, "nonce": nonce,
		"iat": time.Now().Unix(), "exp": time.Now().Add(5 * time.Minute).Unix(),
		"email": pending.who.Email, "email_verified": pending.who.EmailVerified,
		"name": pending.who.Name, "preferred_username": pending.who.Username,
		// A provider may assert roles. The application must not read them.
		"role": "admin", "urn:zitadel:iam:org:project:roles": map[string]any{"admin": map[string]string{"1": "x"}},
	})
	tok.Header["kid"] = "k1"
	signed, err := tok.SignedString(key)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "token_type": "Bearer", "id_token": signed})
}

// approve plays the provider's browser step: who signs in for the attempt the
// application started at authURL. It returns the code and state the provider
// would send back.
func (p *fakeProvider) approve(t *testing.T, authURL string, who person) (code, state string) {
	t.Helper()
	u, err := url.Parse(authURL)
	require.NoError(t, err)
	q := u.Query()
	require.Equal(t, oidcClientID, q.Get("client_id"))
	require.Equal(t, "S256", q.Get("code_challenge_method"), "the application must use PKCE")
	require.NotEmpty(t, q.Get("code_challenge"))
	require.NotEmpty(t, q.Get("nonce"))
	require.Contains(t, q.Get("scope"), "openid")
	code = uuid.NewString()
	p.mu.Lock()
	p.codes[code] = pendingCode{who: who, nonce: q.Get("nonce"), challenge: q.Get("code_challenge")}
	p.mu.Unlock()
	return code, q.Get("state")
}

// newOIDCServer builds an application server that signs people in through
// the fake provider, over the suite's shared database.
func newOIDCServer(t *testing.T, p *fakeProvider) *httptest.Server {
	t.Helper()
	return newOIDCServerVia(t, p, "")
}

// newOIDCServerVia is newOIDCServer with the provider's private address set.
func newOIDCServerVia(t *testing.T, p *fakeProvider, internalURL string) *httptest.Server {
	t.Helper()
	cfg := oidcauth.Config{
		Issuer: p.srv.URL, ClientID: oidcClientID, ClientSecret: oidcClientSecret,
		RedirectURL: oidcAppBase + "/api/auth/callback", InternalURL: internalURL,
	}
	srv := httptest.NewServer(server.NewServerWithProvider(t.Context(), testStore, newFakeTitleProvider(),
		"test-secret", metrics.New(nil), server.WithOIDC(cfg, oidcAppBase)))
	t.Cleanup(srv.Close)
	return srv
}

var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// startSignIn calls GET /auth/login and returns where the browser is sent and
// the flow cookie it was given.
func startSignIn(t *testing.T, srv *httptest.Server, query string) (authURL string, cookie *http.Cookie) {
	t.Helper()
	resp, err := noRedirect.Get(srv.URL + "/auth/login" + query)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusFound, resp.StatusCode)
	for _, c := range resp.Cookies() {
		if c.Value != "" {
			cookie = c
		}
	}
	require.NotNil(t, cookie, "the sign-in must set its flow cookie")
	return resp.Header.Get("Location"), cookie
}

// finishSignIn calls GET /auth/callback as the browser returning from the
// provider, and returns where the application sends it next.
func finishSignIn(t *testing.T, srv *httptest.Server, code, state string, cookie *http.Cookie) *url.URL {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/auth/callback?"+url.Values{"code": {code}, "state": {state}}.Encode(), nil)
	require.NoError(t, err)
	if cookie != nil {
		req.AddCookie(&http.Cookie{Name: cookie.Name, Value: cookie.Value})
	}
	resp, err := noRedirect.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusFound, resp.StatusCode)
	loc, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)
	return loc
}

// signInThroughProvider runs the whole browser journey for who and returns
// where the application finally sends the browser.
func signInThroughProvider(t *testing.T, srv *httptest.Server, p *fakeProvider, who person) *url.URL {
	t.Helper()
	authURL, cookie := startSignIn(t, srv, "")
	code, state := p.approve(t, authURL, who)
	return finishSignIn(t, srv, code, state, cookie)
}

// loginCodeFrom reads the single-use code out of a successful landing URL.
func loginCodeFrom(t *testing.T, landing *url.URL) string {
	t.Helper()
	require.Equal(t, "/auth/complete", landing.Path, "expected a successful sign-in, got %s", landing)
	frag, err := url.ParseQuery(landing.Fragment)
	require.NoError(t, err)
	require.NotEmpty(t, frag.Get("code"))
	return frag.Get("code")
}

// failureReason reads the reason code out of a redirect back to the login page.
func failureReason(t *testing.T, landing *url.URL) string {
	t.Helper()
	require.Equal(t, "/login", landing.Path, "expected a refused sign-in, got %s", landing)
	return landing.Query().Get("reason")
}

// exchangeLoginCode trades the code for the login response.
func exchangeLoginCode(t *testing.T, srv *httptest.Server, code string) (int, auth.LoginResponse) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"code": code})
	resp, err := http.Post(srv.URL+"/auth/exchange", "application/json", bytes.NewReader(body))
	require.NoError(t, err)
	defer resp.Body.Close()
	var out auth.LoginResponse
	if resp.StatusCode == http.StatusOK {
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	}
	return resp.StatusCode, out
}

// signedIn takes who all the way to a working session.
func signedIn(t *testing.T, srv *httptest.Server, p *fakeProvider, who person) auth.LoginResponse {
	t.Helper()
	status, resp := exchangeLoginCode(t, srv, loginCodeFrom(t, signInThroughProvider(t, srv, p, who)))
	require.Equal(t, http.StatusOK, status)
	require.NotEmpty(t, resp.AccessToken)
	return resp
}

func getWithToken(t *testing.T, srv *httptest.Server, path, token string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, srv.URL+path, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	return resp.StatusCode
}

func countUsers(t *testing.T) int {
	t.Helper()
	var n int
	require.NoError(t, testPool.QueryRow(context.Background(), `SELECT count(*) FROM users`).Scan(&n))
	return n
}

func authProvider(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	resp, err := http.Get(srv.URL + "/auth/config")
	require.NoError(t, err)
	defer resp.Body.Close()
	var out struct {
		Provider string `json:"provider"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	return out.Provider
}

// stripAPIPrefix stands in for the reverse proxy in front of the application:
// the browser asks for /api/..., the application is served the path without
// the prefix. Cookies are scoped to the path the browser sees.
type stripAPIPrefix struct{}

func (stripAPIPrefix) RoundTrip(r *http.Request) (*http.Response, error) {
	out := r.Clone(r.Context())
	out.URL.Path = strings.TrimPrefix(r.URL.Path, "/api")
	return http.DefaultTransport.RoundTrip(out)
}

// newBrowser is a client that keeps cookies, as a real browser does, and does
// not follow redirects, so each step can be inspected.
func newBrowser(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	return &http.Client{Jar: jar, Transport: stripAPIPrefix{}, CheckRedirect: noRedirect.CheckRedirect}
}

// browserGet fetches path, as the browser sees it, and returns the redirect target.
func browserGet(t *testing.T, b *http.Client, srv *httptest.Server, path string) *url.URL {
	t.Helper()
	resp, err := b.Get(srv.URL + path)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusFound, resp.StatusCode)
	loc, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)
	return loc
}

// browserFinish returns b from the provider to the application's callback.
func browserFinish(t *testing.T, b *http.Client, srv *httptest.Server, code, state string) *url.URL {
	t.Helper()
	return browserGet(t, b, srv, "/api/auth/callback?"+url.Values{"code": {code}, "state": {state}}.Encode())
}

// flowCookies counts the unfinished sign-in attempts b is holding for srv.
func flowCookies(t *testing.T, b *http.Client, srv *httptest.Server) int {
	t.Helper()
	u, err := url.Parse(srv.URL + "/api/auth/callback")
	require.NoError(t, err)
	n := 0
	for _, c := range b.Jar.Cookies(u) {
		if strings.HasPrefix(c.Name, "ac_signin_") {
			n++
		}
	}
	return n
}

// privateDoor is a second address for p, as a provider on a private network
// has. It records the paths asked of it.
func privateDoor(t *testing.T, p *fakeProvider) (addr string, seen func() []string) {
	t.Helper()
	target, err := url.Parse(p.srv.URL)
	require.NoError(t, err)
	proxy := httputil.NewSingleHostReverseProxy(target)
	var mu sync.Mutex
	var paths []string
	door := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(door.Close)
	return door.URL, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), paths...)
	}
}

func tamper(c *http.Cookie) *http.Cookie {
	payload, mac, _ := strings.Cut(c.Value, ".")
	raw, _ := base64.RawURLEncoding.DecodeString(payload)
	raw = bytes.Replace(raw, []byte(`"s":"`), []byte(`"s":"x`), 1)
	return &http.Cookie{Name: c.Name, Value: base64.RawURLEncoding.EncodeToString(raw) + "." + mac}
}

func jsonBody(t *testing.T, v any) *bytes.Reader {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return bytes.NewReader(raw)
}
