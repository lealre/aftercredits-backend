package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lealre/movies-backend/internal/api"
	"github.com/lealre/movies-backend/internal/mail"
	"github.com/lealre/movies-backend/internal/services/accounts"
	"github.com/stretchr/testify/require"
)

// capturingMailer stands in for the mail provider: it keeps what would have
// been sent so a test can read the link out of it.
type capturingMailer struct {
	mu   sync.Mutex
	sent []mail.Message
}

func (m *capturingMailer) Send(_ context.Context, msg mail.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, msg)
	return nil
}

func (m *capturingMailer) reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = nil
}

func (m *capturingMailer) to(address string) []mail.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []mail.Message
	for _, msg := range m.sent {
		if msg.To == address {
			out = append(out, msg)
		}
	}
	return out
}

// waitForMail returns the n-th mail (1-based) sent to address. Mail is sent
// after the response, so the test has to wait for it.
func waitForMail(t *testing.T, address string, n int) mail.Message {
	t.Helper()
	var got []mail.Message
	require.Eventually(t, func() bool {
		got = testMailer.to(address)
		return len(got) >= n
	}, 2*time.Second, 10*time.Millisecond, "expected mail number %d to %s", n, address)
	return got[n-1]
}

// expectNoMail asserts nothing is sent to address. It waits a moment first,
// because a send that should not happen would also happen after the response.
func expectNoMail(t *testing.T, address string) {
	t.Helper()
	time.Sleep(150 * time.Millisecond)
	require.Empty(t, testMailer.to(address), "no mail should be sent to %s", address)
}

// tokenFromMail pulls the single-use token out of the link in a mail.
func tokenFromMail(t *testing.T, msg mail.Message) string {
	t.Helper()
	for _, field := range strings.Fields(msg.Text) {
		if !strings.Contains(field, "?token=") {
			continue
		}
		u, err := url.Parse(field)
		require.NoError(t, err)
		token := u.Query().Get("token")
		require.NotEmpty(t, token)
		return token
	}
	t.Fatalf("no link with a token in mail: %q", msg.Text)
	return ""
}

// postPublic sends an unauthenticated JSON POST and returns the status with
// the decoded message (errorMessage for an error, message otherwise).
func postPublic(t *testing.T, path string, body any) (int, string) {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	resp, err := http.Post(testServer.URL+path, "application/json", bytes.NewBuffer(raw))
	require.NoError(t, err)
	defer resp.Body.Close()
	var decoded struct {
		api.ErrorResponse
		api.DefaultResponse
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&decoded))
	if decoded.ErrorMessage != "" {
		return resp.StatusCode, decoded.ErrorMessage
	}
	return resp.StatusCode, decoded.Message
}

func openSignup(t *testing.T) {
	t.Helper()
	t.Setenv("SIGNUP_ENABLED", "true")
}

func signUp(t *testing.T, req accounts.SignupRequest) (int, string) {
	t.Helper()
	return postPublic(t, "/signup", req)
}

func verifyEmail(t *testing.T, token string) (int, string) {
	t.Helper()
	return postPublic(t, "/auth/verify-email", accounts.TokenRequest{Token: token})
}

func resendVerification(t *testing.T, email string) (int, string) {
	t.Helper()
	return postPublic(t, "/auth/resend-verification", accounts.EmailRequest{Email: email})
}

func forgotPassword(t *testing.T, email string) (int, string) {
	t.Helper()
	return postPublic(t, "/auth/forgot-password", accounts.EmailRequest{Email: email})
}

func resetPassword(t *testing.T, token, newPassword string) (int, string) {
	t.Helper()
	return postPublic(t, "/auth/reset-password", accounts.ResetPasswordRequest{Token: token, NewPassword: newPassword})
}

// logIn attempts a login by email and returns the status and message, or the
// access token on success.
func logIn(t *testing.T, email, password string) (int, string) {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"email": email, "password": password})
	require.NoError(t, err)
	resp, err := http.Post(testServer.URL+"/login", "application/json", bytes.NewBuffer(raw))
	require.NoError(t, err)
	defer resp.Body.Close()
	var decoded struct {
		ErrorMessage string `json:"errorMessage"`
		AccessToken  string `json:"accessToken"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&decoded))
	if resp.StatusCode == http.StatusOK {
		return resp.StatusCode, decoded.AccessToken
	}
	return resp.StatusCode, decoded.ErrorMessage
}

// signedUpAndConfirmed takes a new account through sign-up and confirmation.
func signedUpAndConfirmed(t *testing.T, req accounts.SignupRequest) {
	t.Helper()
	openSignup(t)
	status, _ := signUp(t, req)
	require.Equal(t, http.StatusAccepted, status)
	status, _ = verifyEmail(t, tokenFromMail(t, waitForMail(t, req.Email, 1)))
	require.Equal(t, http.StatusOK, status)
}

// expireAccountTokens moves every stored token's expiry into the past.
func expireAccountTokens(t *testing.T) {
	t.Helper()
	_, err := testPool.Exec(context.Background(), `UPDATE account_tokens SET expires_at = now() - interval '1 minute'`)
	require.NoError(t, err)
}

func countUsersWithEmail(t *testing.T, email string) int {
	t.Helper()
	var n int
	require.NoError(t, testPool.QueryRow(context.Background(), `SELECT count(*) FROM users WHERE email = $1`, email).Scan(&n))
	return n
}
