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
		msg := GroupInvite("a@example.com", "Ana", "Friday Films", "https://x.test/invite?token=SECRET-TOKEN", "")
		require.NoError(t, s.Send(context.Background(), msg))
		assert.Contains(t, out.String(), "a@example.com")
		assert.Contains(t, out.String(), msg.Subject)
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
		msg := GroupInvite("new@example.com", "Ana", "Friday Films", "https://x.test/invite?token=abc", "")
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
		err := s.Send(context.Background(), GroupInvite("a@example.com", "Ana", "Friday Films", "https://x.test", ""))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "403")
		assert.Contains(t, err.Error(), "domain is not verified")
		assert.NotContains(t, err.Error(), "test-key")
	})
}

func TestGroupInvite(t *testing.T) {
	const link = "https://x.test/go?token=abc123"

	t.Run("carries its link in both parts and names the inviter and the group", func(t *testing.T) {
		msg := GroupInvite("a@example.com", "Ana", "Friday Films", link, "")
		assert.Equal(t, "a@example.com", msg.To)
		assert.Contains(t, msg.Text, link)
		assert.Contains(t, msg.HTML, "token=abc123")
		assert.Contains(t, msg.Text, `Ana invited you to join the group "Friday Films"`)
	})

	t.Run("the subject never carries anything a user typed", func(t *testing.T) {
		a := GroupInvite("a@example.com", "Ana", "Friday Films", link, "")
		b := GroupInvite("a@example.com", "WIN A PRIZE", "claim now", link, "")
		assert.Equal(t, a.Subject, b.Subject)
	})

	t.Run("names are escaped in the HTML part", func(t *testing.T) {
		msg := GroupInvite("a@example.com", `<script>alert(1)</script>`, `<b>Group</b>`, link, "")
		assert.NotContains(t, msg.HTML, "<script>")
		assert.NotContains(t, msg.HTML, "<b>Group</b>")
		assert.Contains(t, msg.HTML, "&lt;script&gt;")
	})

	t.Run("a name that reads as an address, or is too long, is left out", func(t *testing.T) {
		for _, bad := range []string{
			"visit evil.example now", "http://evil.example", "WWW.evil.example", "hxxp://x", "me@evil.example",
			"evil\u200b.example/x", strings.Repeat("a", 41), "prize\r\nBcc: x@evil.example",
		} {
			msg := GroupInvite("a@example.com", bad, bad, link, "")
			assert.NotContains(t, msg.Text, "evil", bad)
			assert.NotContains(t, msg.HTML, "evil", bad)
			assert.NotContains(t, msg.Subject, "evil", bad)
			assert.Contains(t, msg.Text, "Someone invited you to join a group on After Credits", bad)
		}
	})

	t.Run("ordinary names survive, tidied", func(t *testing.T) {
		msg := GroupInvite("a@example.com", "  Zoë   O'Neil ", "Sat. night crew", link, "")
		assert.Contains(t, msg.Text, `Zoë O'Neil invited you to join the group "Sat. night crew"`)
	})
}
