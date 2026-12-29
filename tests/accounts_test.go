package tests

import (
	"context"
	"net/http"
	"sync"
	"testing"

	"github.com/lealre/movies-backend/internal/models"
	"github.com/lealre/movies-backend/internal/services/accounts"
	"github.com/lealre/movies-backend/internal/services/users"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var newcomer = accounts.SignupRequest{
	Username: "newcomer",
	Name:     "New Comer",
	Email:    "newcomer@example.com",
	Password: "a-long-enough-password",
}

func TestSignUp(t *testing.T) {
	t.Run("refused while sign-up is closed, which is the default", func(t *testing.T) {
		resetDB(t)
		status, msg := signUp(t, newcomer)
		assert.Equal(t, http.StatusForbidden, status)
		assert.Equal(t, accounts.ErrSignupClosed.Error(), msg)
		assert.Zero(t, countUsersWithEmail(t, newcomer.Email))
		expectNoMail(t, newcomer.Email)
	})

	t.Run("creates an unconfirmed ordinary user and mails a confirmation link", func(t *testing.T) {
		resetDB(t)
		openSignup(t)
		status, _ := signUp(t, newcomer)
		require.Equal(t, http.StatusAccepted, status)

		user, err := testStore.GetUserByEmail(context.Background(), newcomer.Email)
		require.NoError(t, err)
		assert.Nil(t, user.EmailVerifiedAt)
		assert.Equal(t, models.RoleUser, user.Role)
		assert.True(t, user.IsActive)

		msg := waitForMail(t, newcomer.Email, 1)
		assert.Contains(t, msg.Text, "/confirm-email?token=")
	})

	t.Run("a role in the request body is ignored", func(t *testing.T) {
		resetDB(t)
		openSignup(t)
		status, _ := postPublic(t, "/signup", map[string]any{
			"username": newcomer.Username, "email": newcomer.Email, "password": newcomer.Password,
			"role": "admin", "isActive": true, "emailVerifiedAt": "2020-01-01T00:00:00Z",
		})
		require.Equal(t, http.StatusAccepted, status)
		user, err := testStore.GetUserByEmail(context.Background(), newcomer.Email)
		require.NoError(t, err)
		assert.Equal(t, models.RoleUser, user.Role)
		assert.Nil(t, user.EmailVerifiedAt)
	})

	t.Run("the address is stored lowercased and trimmed", func(t *testing.T) {
		resetDB(t)
		openSignup(t)
		req := newcomer
		req.Email = "  NewComer@Example.COM "
		status, _ := signUp(t, req)
		require.Equal(t, http.StatusAccepted, status)
		assert.Equal(t, 1, countUsersWithEmail(t, "newcomer@example.com"))
	})

	t.Run("a known address gets the same answer, no second account and no mail", func(t *testing.T) {
		resetDB(t)
		openSignup(t)
		addUser(t, users.NewUserRequest{Username: "existing", Email: "taken@example.com", Password: "testpass"})

		req := newcomer
		req.Email = "Taken@example.com"
		status, msg := signUp(t, req)
		fresh := newcomer
		freshStatus, freshMsg := signUp(t, fresh)

		assert.Equal(t, freshStatus, status)
		assert.Equal(t, freshMsg, msg)
		assert.Equal(t, 1, countUsersWithEmail(t, "taken@example.com"))
		expectNoMail(t, "taken@example.com")
	})

	t.Run("a taken username is reported", func(t *testing.T) {
		resetDB(t)
		openSignup(t)
		addUser(t, users.NewUserRequest{Username: newcomer.Username, Email: "other@example.com", Password: "testpass"})
		status, msg := signUp(t, newcomer)
		assert.Equal(t, http.StatusConflict, status)
		assert.Equal(t, accounts.ErrUsernameTaken.Error(), msg)
	})

	t.Run("invalid input is rejected", func(t *testing.T) {
		resetDB(t)
		openSignup(t)
		cases := map[string]func(*accounts.SignupRequest){
			"missing email":     func(r *accounts.SignupRequest) { r.Email = "" },
			"missing username":  func(r *accounts.SignupRequest) { r.Username = " " },
			"missing password":  func(r *accounts.SignupRequest) { r.Password = "" },
			"malformed email":   func(r *accounts.SignupRequest) { r.Email = "not-an-email" },
			"short password":    func(r *accounts.SignupRequest) { r.Password = "short" },
			"username with '@'": func(r *accounts.SignupRequest) { r.Username = "a@b" },
		}
		for name, mutate := range cases {
			req := newcomer
			mutate(&req)
			status, _ := signUp(t, req)
			assert.Equal(t, http.StatusBadRequest, status, name)
		}
		assert.Zero(t, countUsersWithEmail(t, newcomer.Email))
	})
}

func TestEmailConfirmation(t *testing.T) {
	t.Run("an unconfirmed account cannot log in, even with the right password", func(t *testing.T) {
		resetDB(t)
		openSignup(t)
		signUp(t, newcomer)
		status, msg := logIn(t, newcomer.Email, newcomer.Password)
		assert.Equal(t, http.StatusForbidden, status)
		assert.Equal(t, accounts.ErrEmailNotVerified.Error(), msg)
	})

	t.Run("a wrong password on an unconfirmed account looks like any wrong password", func(t *testing.T) {
		resetDB(t)
		openSignup(t)
		signUp(t, newcomer)
		status, _ := logIn(t, newcomer.Email, "the-wrong-password")
		assert.Equal(t, http.StatusUnauthorized, status)
	})

	t.Run("following the link confirms the address and login works", func(t *testing.T) {
		resetDB(t)
		signedUpAndConfirmed(t, newcomer)
		status, token := logIn(t, newcomer.Email, newcomer.Password)
		assert.Equal(t, http.StatusOK, status)
		assert.NotEmpty(t, token)
	})

	t.Run("a link works once", func(t *testing.T) {
		resetDB(t)
		openSignup(t)
		signUp(t, newcomer)
		token := tokenFromMail(t, waitForMail(t, newcomer.Email, 1))
		status, _ := verifyEmail(t, token)
		require.Equal(t, http.StatusOK, status)
		status, msg := verifyEmail(t, token)
		assert.Equal(t, http.StatusBadRequest, status)
		assert.Equal(t, accounts.ErrInvalidToken.Error(), msg)
	})

	t.Run("an expired, unknown or empty link is refused", func(t *testing.T) {
		resetDB(t)
		openSignup(t)
		signUp(t, newcomer)
		token := tokenFromMail(t, waitForMail(t, newcomer.Email, 1))
		expireAccountTokens(t)

		status, _ := verifyEmail(t, token)
		assert.Equal(t, http.StatusBadRequest, status, "expired")
		status, _ = verifyEmail(t, "not-a-real-token")
		assert.Equal(t, http.StatusBadRequest, status, "unknown")
		status, _ = verifyEmail(t, "")
		assert.Equal(t, http.StatusBadRequest, status, "empty")

		status, _ = logIn(t, newcomer.Email, newcomer.Password)
		assert.Equal(t, http.StatusForbidden, status)
	})

	t.Run("a reset link cannot be used to confirm an address", func(t *testing.T) {
		resetDB(t)
		openSignup(t)
		signUp(t, newcomer)
		waitForMail(t, newcomer.Email, 1)
		forgotPassword(t, newcomer.Email)
		resetToken := tokenFromMail(t, waitForMail(t, newcomer.Email, 2))
		status, _ := verifyEmail(t, resetToken)
		assert.Equal(t, http.StatusBadRequest, status)
	})

	t.Run("asking again sends a new link and retires the old one", func(t *testing.T) {
		resetDB(t)
		openSignup(t)
		signUp(t, newcomer)
		first := tokenFromMail(t, waitForMail(t, newcomer.Email, 1))
		status, _ := resendVerification(t, newcomer.Email)
		require.Equal(t, http.StatusAccepted, status)
		second := tokenFromMail(t, waitForMail(t, newcomer.Email, 2))

		status, _ = verifyEmail(t, first)
		assert.Equal(t, http.StatusBadRequest, status, "the first link no longer works")
		status, _ = verifyEmail(t, second)
		assert.Equal(t, http.StatusOK, status)
	})

	t.Run("asking again answers the same for unknown and confirmed addresses, and sends nothing", func(t *testing.T) {
		resetDB(t)
		signedUpAndConfirmed(t, newcomer)
		testMailer.reset()

		known, knownMsg := resendVerification(t, newcomer.Email)
		unknown, unknownMsg := resendVerification(t, "nobody@example.com")
		assert.Equal(t, http.StatusAccepted, known)
		assert.Equal(t, known, unknown)
		assert.Equal(t, knownMsg, unknownMsg)
		expectNoMail(t, newcomer.Email)
		expectNoMail(t, "nobody@example.com")
	})

	t.Run("at most three links per hour are mailed to one account", func(t *testing.T) {
		resetDB(t)
		openSignup(t)
		signUp(t, newcomer) // 1
		for i := 0; i < 4; i++ {
			status, _ := resendVerification(t, newcomer.Email)
			require.Equal(t, http.StatusAccepted, status)
		}
		waitForMail(t, newcomer.Email, 3)
		expectNoMail(t, "nobody@example.com") // lets any stray send land
		assert.Len(t, testMailer.to(newcomer.Email), 3)
	})
}

func TestPasswordReset(t *testing.T) {
	const newPassword = "another-long-password"

	t.Run("the same answer for known and unknown addresses, and mail only for the known one", func(t *testing.T) {
		resetDB(t)
		signedUpAndConfirmed(t, newcomer)
		known, knownMsg := forgotPassword(t, newcomer.Email)
		unknown, unknownMsg := forgotPassword(t, "nobody@example.com")
		assert.Equal(t, http.StatusAccepted, known)
		assert.Equal(t, known, unknown)
		assert.Equal(t, knownMsg, unknownMsg)
		msg := waitForMail(t, newcomer.Email, 2)
		assert.Contains(t, msg.Text, "/reset-password?token=")
		expectNoMail(t, "nobody@example.com")
	})

	t.Run("the link sets a new password; the old one stops working", func(t *testing.T) {
		resetDB(t)
		signedUpAndConfirmed(t, newcomer)
		forgotPassword(t, newcomer.Email)
		token := tokenFromMail(t, waitForMail(t, newcomer.Email, 2))

		status, _ := resetPassword(t, token, newPassword)
		require.Equal(t, http.StatusOK, status)

		status, _ = logIn(t, newcomer.Email, newcomer.Password)
		assert.Equal(t, http.StatusUnauthorized, status)
		status, _ = logIn(t, newcomer.Email, newPassword)
		assert.Equal(t, http.StatusOK, status)
	})

	t.Run("a reset signs out every existing session", func(t *testing.T) {
		resetDB(t)
		signedUpAndConfirmed(t, newcomer)
		_, session := logIn(t, newcomer.Email, newcomer.Password)

		forgotPassword(t, newcomer.Email)
		token := tokenFromMail(t, waitForMail(t, newcomer.Email, 2))
		status, _ := resetPassword(t, token, newPassword)
		require.Equal(t, http.StatusOK, status)

		req, err := http.NewRequest(http.MethodGet, testServer.URL+"/users/me", nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+session)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	})

	t.Run("a link works once, even when used twice at the same moment", func(t *testing.T) {
		resetDB(t)
		signedUpAndConfirmed(t, newcomer)
		forgotPassword(t, newcomer.Email)
		token := tokenFromMail(t, waitForMail(t, newcomer.Email, 2))

		statuses := make([]int, 8)
		var wg sync.WaitGroup
		for i := range statuses {
			wg.Add(1)
			go func() {
				defer wg.Done()
				statuses[i], _ = resetPassword(t, token, newPassword)
			}()
		}
		wg.Wait()

		ok := 0
		for _, s := range statuses {
			if s == http.StatusOK {
				ok++
			}
		}
		assert.Equal(t, 1, ok, "exactly one of the concurrent uses succeeds: %v", statuses)
	})

	t.Run("a rejected password does not use up the link", func(t *testing.T) {
		resetDB(t)
		signedUpAndConfirmed(t, newcomer)
		forgotPassword(t, newcomer.Email)
		token := tokenFromMail(t, waitForMail(t, newcomer.Email, 2))

		status, _ := resetPassword(t, token, "short")
		require.Equal(t, http.StatusBadRequest, status)
		status, _ = resetPassword(t, token, newPassword)
		assert.Equal(t, http.StatusOK, status)
	})

	t.Run("an expired or unknown link is refused, and so is a confirmation link", func(t *testing.T) {
		resetDB(t)
		openSignup(t)
		signUp(t, newcomer)
		confirmToken := tokenFromMail(t, waitForMail(t, newcomer.Email, 1))
		status, _ := resetPassword(t, confirmToken, newPassword)
		assert.Equal(t, http.StatusBadRequest, status, "confirmation link")

		forgotPassword(t, newcomer.Email)
		token := tokenFromMail(t, waitForMail(t, newcomer.Email, 2))
		expireAccountTokens(t)
		status, _ = resetPassword(t, token, newPassword)
		assert.Equal(t, http.StatusBadRequest, status, "expired")
		status, _ = resetPassword(t, "not-a-real-token", newPassword)
		assert.Equal(t, http.StatusBadRequest, status, "unknown")
	})

	t.Run("resetting through the mailbox also confirms the address", func(t *testing.T) {
		resetDB(t)
		openSignup(t)
		signUp(t, newcomer)
		waitForMail(t, newcomer.Email, 1)
		forgotPassword(t, newcomer.Email)
		token := tokenFromMail(t, waitForMail(t, newcomer.Email, 2))
		status, _ := resetPassword(t, token, newPassword)
		require.Equal(t, http.StatusOK, status)
		status, _ = logIn(t, newcomer.Email, newPassword)
		assert.Equal(t, http.StatusOK, status)
	})

	t.Run("a deactivated account is sent nothing", func(t *testing.T) {
		resetDB(t)
		signedUpAndConfirmed(t, newcomer)
		user, err := testStore.GetUserByEmail(context.Background(), newcomer.Email)
		require.NoError(t, err)
		require.NoError(t, testStore.SetUserActive(context.Background(), user.Id, false))
		testMailer.reset()

		status, _ := forgotPassword(t, newcomer.Email)
		assert.Equal(t, http.StatusAccepted, status)
		expectNoMail(t, newcomer.Email)
	})
}

func TestAccountsCreatedByAnAdminAreConfirmed(t *testing.T) {
	t.Run("an account an administrator creates can log in straight away", func(t *testing.T) {
		resetDB(t)
		created, err := users.AddUser(testStore, context.Background(), users.NewUserRequest{
			Username: "byadmin", Email: "byadmin@example.com", Password: "a-long-enough-password",
		})
		require.NoError(t, err)
		assert.NotNil(t, getUserFromDb(t, created.Id).EmailVerifiedAt)
		status, _ := logIn(t, "byadmin@example.com", "a-long-enough-password")
		assert.Equal(t, http.StatusOK, status)
	})
}
