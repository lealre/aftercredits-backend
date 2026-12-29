// Package mail sends the application's transactional email: address
// confirmation, password reset and group invitations.
//
// Callers depend on the Sender interface and build messages with the
// constructors in templates.go. Which Sender is used is decided once, at
// startup, by FromEnv.
package mail

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
)

// Message is one email to one recipient. Both bodies are always set: the
// plain-text part is what a client shows when it will not render HTML, and
// what spam filters expect to find next to the HTML part.
type Message struct {
	To      string
	Subject string
	Text    string
	HTML    string
}

// Sender delivers a Message. Implementations must be safe for concurrent use.
type Sender interface {
	Send(ctx context.Context, msg Message) error
}

// ErrNotConfigured is returned by FromEnv when a provider is selected but its
// settings are incomplete.
var ErrNotConfigured = errors.New("mail: provider selected but not fully configured")

// FromEnv builds the Sender the environment asks for.
//
//	MAIL_PROVIDER=log     (default) write the message to the log, deliver nothing
//	MAIL_PROVIDER=resend  deliver through Resend; needs RESEND_API_KEY and MAIL_FROM
//
// The default delivers nothing on purpose: a development machine or a test run
// must never email a real person because a variable was left unset.
func FromEnv() (Sender, error) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MAIL_PROVIDER"))) {
	case "", "log":
		return LogSender{Logger: slog.Default()}, nil
	case "resend":
		key, from := os.Getenv("RESEND_API_KEY"), os.Getenv("MAIL_FROM")
		if key == "" || from == "" {
			return nil, ErrNotConfigured
		}
		return NewResendSender(key, from), nil
	default:
		return nil, errors.New("mail: unknown MAIL_PROVIDER (use log or resend)")
	}
}

// LogSender records that a message would have been sent. It logs the
// recipient and subject only: bodies carry single-use links, which do not
// belong in logs.
type LogSender struct {
	Logger *slog.Logger
}

func (s LogSender) Send(_ context.Context, msg Message) error {
	logger := s.Logger
	if logger == nil {
		logger = slog.Default()
	}
	logger.Info("mail not delivered (log provider)", "to", msg.To, "subject", msg.Subject)
	return nil
}
