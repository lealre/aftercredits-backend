package tests

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/lealre/movies-backend/internal/models"
	"github.com/lealre/movies-backend/internal/services/users"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var ana = person{Subject: "sub-ana", Email: "ana@example.com", EmailVerified: true, Name: "Ana Lima", Username: "ana"}

func TestProviderSignIn_Mode(t *testing.T) {
	t.Run("without a provider the application checks passwords itself", func(t *testing.T) {
		assert.Equal(t, "password", authProvider(t, testServer))
		resp, err := noRedirect.Get(testServer.URL + "/auth/login")
		require.NoError(t, err)
		defer resp.Body.Close()
		assert.Equal(t, http.StatusNotFound, resp.StatusCode)
	})

	t.Run("with a provider, password login is refused: one way in, not two", func(t *testing.T) {
		resetDB(t)
		srv := newOIDCServer(t, newFakeProvider(t))
		assert.Equal(t, "oidc", authProvider(t, srv))

		seedUserInStore(t, users.NewUserRequest{Username: "old", Email: "old@example.com", Password: "testpass"})
		resp, err := http.Post(srv.URL+"/login", "application/json",
			jsonBody(t, map[string]string{"username": "old", "password": "testpass"}))
		require.NoError(t, err)
		defer resp.Body.Close()
		assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	})
}

func TestProviderSignIn_Accounts(t *testing.T) {
	t.Run("a first sign-in creates an ordinary account and a working session", func(t *testing.T) {
		resetDB(t)
		p := newFakeProvider(t)
		srv := newOIDCServer(t, p)

		resp := signedIn(t, srv, p, ana)
		assert.Equal(t, "ana@example.com", resp.Email)
		assert.Equal(t, "ana", resp.Username)
		assert.Equal(t, "Ana Lima", resp.Name)
		assert.Equal(t, http.StatusOK, getWithToken(t, srv, "/users/me", resp.AccessToken))

		user := getUserFromDb(t, resp.Id)
		assert.Equal(t, models.RoleUser, user.Role, "a role asserted by the provider must be ignored")
		require.NotNil(t, user.OidcSubject)
		assert.Equal(t, ana.Subject, *user.OidcSubject)
		assert.Empty(t, user.PasswordHash)
	})

	t.Run("signing in again is the same account, not a second one", func(t *testing.T) {
		resetDB(t)
		p := newFakeProvider(t)
		srv := newOIDCServer(t, p)
		first := signedIn(t, srv, p, ana)
		second := signedIn(t, srv, p, ana)
		assert.Equal(t, first.Id, second.Id)
		assert.Equal(t, 1, countUsers(t))
	})

	t.Run("a changed address at the provider is still the same account", func(t *testing.T) {
		resetDB(t)
		p := newFakeProvider(t)
		srv := newOIDCServer(t, p)
		first := signedIn(t, srv, p, ana)
		moved := ana
		moved.Email = "ana.new@example.com"
		second := signedIn(t, srv, p, moved)
		assert.Equal(t, first.Id, second.Id)
	})

	t.Run("an account that predates the provider is linked by its confirmed address and keeps what it has", func(t *testing.T) {
		resetDB(t)
		p := newFakeProvider(t)
		srv := newOIDCServer(t, p)
		existing, _ := addUserAdminInDb(t, users.NewUserRequest{Username: "owner", Email: "Ana@Example.com", Password: "testpass"})

		resp := signedIn(t, srv, p, ana)
		assert.Equal(t, existing.Id, resp.Id)
		assert.Equal(t, "owner", resp.Username, "the existing username is kept")
		assert.Equal(t, 1, countUsers(t))
		assert.Equal(t, models.RoleAdmin, getUserFromDb(t, existing.Id).Role, "the role it had here is kept")
	})

	t.Run("an unconfirmed address creates nothing and links nothing", func(t *testing.T) {
		resetDB(t)
		p := newFakeProvider(t)
		srv := newOIDCServer(t, p)
		existing := seedUserInStore(t, users.NewUserRequest{Username: "victim", Email: "ana@example.com", Password: "testpass"})

		attacker := person{Subject: "sub-attacker", Email: "ana@example.com", EmailVerified: false}
		assert.Equal(t, "unverified", failureReason(t, signInThroughProvider(t, srv, p, attacker)))
		assert.Nil(t, getUserFromDb(t, existing.Id).OidcSubject)
		assert.Equal(t, 1, countUsers(t))
	})

	t.Run("an account already known here is refused too while its address is unconfirmed, and comes back once it is confirmed", func(t *testing.T) {
		resetDB(t)
		p := newFakeProvider(t)
		srv := newOIDCServer(t, p)
		first := signedIn(t, srv, p, ana)

		unconfirmed := ana
		unconfirmed.EmailVerified = false
		assert.Equal(t, "unverified", failureReason(t, signInThroughProvider(t, srv, p, unconfirmed)))

		again := signedIn(t, srv, p, ana)
		assert.Equal(t, first.Id, again.Id)
		assert.Equal(t, 1, countUsers(t))
	})

	t.Run("an address already linked to another identity is refused", func(t *testing.T) {
		resetDB(t)
		p := newFakeProvider(t)
		srv := newOIDCServer(t, p)
		signedIn(t, srv, p, ana)
		other := person{Subject: "sub-someone-else", Email: "ana@example.com", EmailVerified: true}
		assert.Equal(t, "conflict", failureReason(t, signInThroughProvider(t, srv, p, other)))
		assert.Equal(t, 1, countUsers(t))
	})

	t.Run("the same address in another letter case is the same account, never a second one", func(t *testing.T) {
		resetDB(t)
		p := newFakeProvider(t)
		srv := newOIDCServer(t, p)
		first := signedIn(t, srv, p, ana)

		// The same person again, as the provider would report them after the
		// address was retyped in capitals: still the one account.
		shouting := ana
		shouting.Email = "ANA@EXAMPLE.COM"
		assert.Equal(t, first.Id, signedIn(t, srv, p, shouting).Id)

		// Another identity with that address, in any case, gets no account.
		other := person{Subject: "sub-someone-else", Email: "Ana@Example.Com", EmailVerified: true}
		assert.Equal(t, "conflict", failureReason(t, signInThroughProvider(t, srv, p, other)))
		assert.Equal(t, 1, countUsers(t))
	})

	t.Run("a deactivated account cannot sign in", func(t *testing.T) {
		resetDB(t)
		p := newFakeProvider(t)
		srv := newOIDCServer(t, p)
		resp := signedIn(t, srv, p, ana)
		require.NoError(t, testStore.SetUserActive(context.Background(), resp.Id, false))
		assert.Equal(t, "disabled", failureReason(t, signInThroughProvider(t, srv, p, ana)))
	})

	t.Run("a taken or unusable username gets a usable one", func(t *testing.T) {
		resetDB(t)
		p := newFakeProvider(t)
		srv := newOIDCServer(t, p)
		seedUserInStore(t, users.NewUserRequest{Username: "ana", Email: "first@example.com", Password: "testpass"})

		taken := signedIn(t, srv, p, ana)
		assert.NotEqual(t, "ana", taken.Username)
		assert.Regexp(t, `^ana-[a-z0-9]{4}$`, taken.Username)

		odd := signedIn(t, srv, p, person{Subject: "sub-odd", Email: "jo.ão+films@example.com", EmailVerified: true, Username: "jo.ão+films@example.com"})
		assert.Regexp(t, `^[a-zA-Z0-9_-]{3,32}$`, odd.Username)
	})
}

func TestProviderSignIn_Protections(t *testing.T) {
	t.Run("the application asks for sign-up when told to", func(t *testing.T) {
		srv := newOIDCServer(t, newFakeProvider(t))
		plain, _ := startSignIn(t, srv, "")
		signup, _ := startSignIn(t, srv, "?signup=1")
		pu, _ := url.Parse(plain)
		su, _ := url.Parse(signup)
		assert.Empty(t, pu.Query().Get("prompt"))
		assert.Equal(t, "create", su.Query().Get("prompt"))
	})

	t.Run("after a refused sign-in the next one opens on the provider's login page, once", func(t *testing.T) {
		resetDB(t)
		p := newFakeProvider(t)
		srv := newOIDCServer(t, p)
		signedIn(t, srv, p, ana)
		other := person{Subject: "sub-someone-else", Email: "ana@example.com", EmailVerified: true}

		b := newBrowser(t)
		authURL := browserGet(t, b, srv, "/api/auth/login")
		assert.Empty(t, authURL.Query().Get("prompt"), "an ordinary sign-in lets the provider reuse its session")
		code, state := p.approve(t, authURL.String(), other)
		assert.Equal(t, "conflict", failureReason(t, browserFinish(t, b, srv, code, state)))

		// Without this the provider would hand the refused identity back again.
		assert.Equal(t, "login", browserGet(t, b, srv, "/api/auth/login").Query().Get("prompt"))
		assert.Empty(t, browserGet(t, b, srv, "/api/auth/login").Query().Get("prompt"), "only the next attempt is affected")
	})

	t.Run("after signing out the next sign-in opens on the provider's login page, once", func(t *testing.T) {
		srv := newOIDCServer(t, newFakeProvider(t))
		b := newBrowser(t)
		browserGet(t, b, srv, "/api/auth/logout")
		assert.Equal(t, "login", browserGet(t, b, srv, "/api/auth/login").Query().Get("prompt"))
		assert.Empty(t, browserGet(t, b, srv, "/api/auth/login").Query().Get("prompt"))
	})

	t.Run("a callback without this browser's flow cookie is refused", func(t *testing.T) {
		resetDB(t)
		p := newFakeProvider(t)
		srv := newOIDCServer(t, p)
		authURL, _ := startSignIn(t, srv, "")
		code, state := p.approve(t, authURL, ana)
		assert.Equal(t, "failed", failureReason(t, finishSignIn(t, srv, code, state, nil)))
		assert.Zero(t, countUsers(t))
	})

	t.Run("a tampered flow cookie is refused", func(t *testing.T) {
		resetDB(t)
		p := newFakeProvider(t)
		srv := newOIDCServer(t, p)
		authURL, cookie := startSignIn(t, srv, "")
		code, state := p.approve(t, authURL, ana)
		assert.Equal(t, "failed", failureReason(t, finishSignIn(t, srv, code, state, tamper(cookie))))
		assert.Zero(t, countUsers(t))
	})

	t.Run("a state that is not this attempt's is refused", func(t *testing.T) {
		resetDB(t)
		p := newFakeProvider(t)
		srv := newOIDCServer(t, p)
		// The attacker starts their own attempt and tries to finish it in the
		// victim's browser (login CSRF): the victim's cookie has another state.
		attackerURL, _ := startSignIn(t, srv, "")
		code, attackerState := p.approve(t, attackerURL, ana)
		_, victimCookie := startSignIn(t, srv, "")
		assert.Equal(t, "failed", failureReason(t, finishSignIn(t, srv, code, attackerState, victimCookie)))
		assert.Zero(t, countUsers(t))
	})

	t.Run("an ID token the provider did not sign, or for another client, or with another nonce, is refused", func(t *testing.T) {
		other, err := rsa.GenerateKey(rand.Reader, 2048)
		require.NoError(t, err)
		cases := map[string]func(*fakeProvider){
			"signed with an unknown key": func(p *fakeProvider) { p.signWith = other },
			"issued for another client":  func(p *fakeProvider) { p.audience = "some-other-app" },
			"carrying another nonce":     func(p *fakeProvider) { p.overrideNonce = "replayed" },
		}
		for name, breakIt := range cases {
			resetDB(t)
			p := newFakeProvider(t)
			srv := newOIDCServer(t, p)
			breakIt(p)
			assert.Equal(t, "failed", failureReason(t, signInThroughProvider(t, srv, p, ana)), name)
			assert.Zero(t, countUsers(t), name)
		}
	})

	t.Run("the code handed to the web app works once", func(t *testing.T) {
		resetDB(t)
		p := newFakeProvider(t)
		srv := newOIDCServer(t, p)
		code := loginCodeFrom(t, signInThroughProvider(t, srv, p, ana))
		status, _ := exchangeLoginCode(t, srv, code)
		require.Equal(t, http.StatusOK, status)
		status, _ = exchangeLoginCode(t, srv, code)
		assert.Equal(t, http.StatusUnauthorized, status)
		status, _ = exchangeLoginCode(t, srv, "made-up")
		assert.Equal(t, http.StatusUnauthorized, status)
	})

	t.Run("signing out ends the provider's session and comes back to the app", func(t *testing.T) {
		p := newFakeProvider(t)
		srv := newOIDCServer(t, p)
		resp, err := noRedirect.Get(srv.URL + "/auth/logout")
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusFound, resp.StatusCode)
		loc, err := url.Parse(resp.Header.Get("Location"))
		require.NoError(t, err)
		assert.Equal(t, p.srv.URL+"/end_session", loc.Scheme+"://"+loc.Host+loc.Path)
		assert.Equal(t, oidcAppBase+"/", loc.Query().Get("post_logout_redirect_uri"))
		assert.Equal(t, oidcClientID, loc.Query().Get("client_id"))
	})

	t.Run("two attempts open in the same browser both finish", func(t *testing.T) {
		resetDB(t)
		p := newFakeProvider(t)
		srv := newOIDCServer(t, p)
		b := newBrowser(t)
		first := browserGet(t, b, srv, "/api/auth/login")
		second := browserGet(t, b, srv, "/api/auth/login")
		code2, state2 := p.approve(t, second.String(), ana)
		assert.NotEmpty(t, loginCodeFrom(t, browserFinish(t, b, srv, code2, state2)))
		code1, state1 := p.approve(t, first.String(), ana)
		assert.NotEmpty(t, loginCodeFrom(t, browserFinish(t, b, srv, code1, state1)))
		assert.Zero(t, flowCookies(t, b, srv), "a finished attempt leaves nothing behind")
	})

	t.Run("an attempt cannot be finished twice", func(t *testing.T) {
		resetDB(t)
		p := newFakeProvider(t)
		srv := newOIDCServer(t, p)
		b := newBrowser(t)
		code, state := p.approve(t, browserGet(t, b, srv, "/api/auth/login").String(), ana)
		assert.NotEmpty(t, loginCodeFrom(t, browserFinish(t, b, srv, code, state)))
		assert.Equal(t, "failed", failureReason(t, browserFinish(t, b, srv, code, state)))
	})

	t.Run("a browser cannot pile up unfinished attempts", func(t *testing.T) {
		p := newFakeProvider(t)
		srv := newOIDCServer(t, p)
		b := newBrowser(t)
		for i := 0; i < 23; i++ {
			browserGet(t, b, srv, "/api/auth/login")
			assert.LessOrEqual(t, flowCookies(t, b, srv), 5)
		}
	})

	t.Run("signing out after a sign-in names the session to end, once", func(t *testing.T) {
		resetDB(t)
		p := newFakeProvider(t)
		srv := newOIDCServer(t, p)
		b := newBrowser(t)
		code, state := p.approve(t, browserGet(t, b, srv, "/api/auth/login").String(), ana)
		require.NotEmpty(t, loginCodeFrom(t, browserFinish(t, b, srv, code, state)))

		hint := browserGet(t, b, srv, "/api/auth/logout").Query().Get("id_token_hint")
		assert.Equal(t, 3, len(strings.Split(hint, ".")), "the hint is the provider's ID token")
		assert.Empty(t, browserGet(t, b, srv, "/api/auth/logout").Query().Get("id_token_hint"), "it is forgotten after use")
	})

	t.Run("with a private address, the server talks to the provider there and the browser does not", func(t *testing.T) {
		resetDB(t)
		p := newFakeProvider(t)
		door, seen := privateDoor(t, p)
		srv := newOIDCServerVia(t, p, door)
		authURL, cookie := startSignIn(t, srv, "")
		assert.True(t, strings.HasPrefix(authURL, p.srv.URL+"/"), "the browser is sent to the public address")
		code, state := p.approve(t, authURL, ana)
		assert.NotEmpty(t, loginCodeFrom(t, finishSignIn(t, srv, code, state, cookie)))
		assert.GreaterOrEqual(t, len(seen()), 3, "metadata, token and keys were fetched privately: %v", seen())
	})

	t.Run("a private address that answers for another issuer is refused", func(t *testing.T) {
		resetDB(t)
		p := newFakeProvider(t)
		other := newFakeProvider(t)
		door, _ := privateDoor(t, other)
		srv := newOIDCServerVia(t, p, door)
		resp, err := noRedirect.Get(srv.URL + "/auth/login")
		require.NoError(t, err)
		defer resp.Body.Close()
		loc, err := url.Parse(resp.Header.Get("Location"))
		require.NoError(t, err)
		assert.Equal(t, "failed", failureReason(t, loc))
	})
}
