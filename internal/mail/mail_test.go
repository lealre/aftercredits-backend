package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFromEnv(t *testing.T) {
	t.Run("defaults to the log sender, which delivers nothing", func(t *testing.T) {
		t.Setenv("MAIL_PROVIDER", "")
		s, err := FromEnv()
		require.NoError(t, err)
		assert.IsType(t, LogSender{}, s)
	})
	t.Run("resend without a key or sender is refused", func(t *testing.T) {
		t.Setenv("MAIL_PROVIDER", "resend")
		t.Setenv("RESEND_API_KEY", "")
		t.Setenv("MAIL_FROM", "noreply@example.com")
		_, err := FromEnv()
		assert.ErrorIs(t, err, ErrNotConfigured)
	})
	t.Run("resend fully configured", func(t *testing.T) {
		t.Setenv("MAIL_PROVIDER", "Resend")
		t.Setenv("RESEND_API_KEY", "k")
		t.Setenv("MAIL_FROM", "noreply@example.com")
		s, err := FromEnv()
		require.NoError(t, err)
		assert.IsType(t, &ResendSender{}, s)
	})
	t.Run("an unknown provider is an error, not a silent fallback", func(t *testing.T) {
		t.Setenv("MAIL_PROVIDER", "smtp")
		_, err := FromEnv()
		assert.Error(t, err)
	})
}

func TestLogSender(t *testing.T) {
	t.Run("logs recipient and subject but never the body", func(t *testing.T) {
		var out bytes.Buffer
		s := LogSender{Logger: slog.New(slog.NewTextHandler(&out, nil))}
		msg := PasswordReset("a@example.com", "https://x.test/reset?token=SECRET-TOKEN")
		require.NoError(t, s.Send(context.Background(), msg))
		assert.Contains(t, out.String(), "a@example.com")
		assert.Contains(t, out.String(), "Reset your After Credits password")
		assert.NotContains(t, out.String(), "SECRET-TOKEN")
	})
}

func TestResendSender(t *testing.T) {
	newSender := func(t *testing.T, h http.HandlerFunc) *ResendSender {
		t.Helper()
		srv := httptest.NewServer(h)
		t.Cleanup(srv.Close)
		s := NewResendSender("test-key", "After Credits <noreply@example.com>")
		s.endpoint = srv.URL
		return s
	}

	t.Run("posts the message with the key as a bearer token", func(t *testing.T) {
		var got resendRequest
		var auth string
		s := newSender(t, func(w http.ResponseWriter, r *http.Request) {
			auth = r.Header.Get("Authorization")
			body, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(body, &got)
			w.WriteHeader(http.StatusOK)
		})
		msg := ConfirmEmail("new@example.com", "https://x.test/confirm?token=abc")
		require.NoError(t, s.Send(context.Background(), msg))
		assert.Equal(t, "Bearer test-key", auth)
		assert.Equal(t, []string{"new@example.com"}, got.To)
		assert.Equal(t, "After Credits <noreply@example.com>", got.From)
		assert.Equal(t, msg.Subject, got.Subject)
		assert.NotEmpty(t, got.HTML)
		assert.NotEmpty(t, got.Text)
	})

	t.Run("a provider error is returned with its status and reason", func(t *testing.T) {
		s := newSender(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"domain is not verified"}`))
		})
		err := s.Send(context.Background(), ConfirmEmail("a@example.com", "https://x.test"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "403")
		assert.Contains(t, err.Error(), "domain is not verified")
		assert.NotContains(t, err.Error(), "test-key")
	})
}

func TestTemplates(t *testing.T) {
	t.Run("every message carries its link in both parts", func(t *testing.T) {
		url := "https://x.test/go?token=abc123"
		for name, msg := range map[string]Message{
			"confirm": ConfirmEmail("a@example.com", url),
			"reset":   PasswordReset("a@example.com", url),
			"invite":  GroupInvite("a@example.com", "Ana", "Friday Films", url),
		} {
			assert.Contains(t, msg.Text, url, name)
			assert.Contains(t, msg.HTML, "token=abc123", name)
			assert.Equal(t, "a@example.com", msg.To, name)
			assert.NotEmpty(t, msg.Subject, name)
		}
	})
	t.Run("user-supplied names are escaped in the HTML part", func(t *testing.T) {
		msg := GroupInvite("a@example.com", `<script>alert(1)</script>`, `<b>Group</b>`, "https://x.test")
		assert.NotContains(t, msg.HTML, "<script>")
		assert.NotContains(t, msg.HTML, "<b>Group</b>")
		assert.True(t, strings.Contains(msg.HTML, "&lt;script&gt;"))
	})
}
