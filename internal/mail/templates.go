package mail

import (
	"bytes"
	"html/template"
	"strings"
)

// The three messages share one layout. Every value that came from a user
// (a name, a group name) goes through html/template, so it is escaped in the
// HTML part; the text part is plain text and needs no escaping.
var layout = template.Must(template.New("layout").Parse(`<!doctype html>
<html><body style="margin:0;padding:24px;background:#0f1115;font-family:-apple-system,Segoe UI,Roboto,sans-serif;color:#e8e8ea">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0"><tr><td align="center">
<table role="presentation" width="480" cellpadding="0" cellspacing="0" style="max-width:480px;background:#181b22;border-radius:12px;padding:32px">
<tr><td style="font-size:18px;font-weight:600;padding-bottom:16px">After Credits</td></tr>
<tr><td style="font-size:15px;line-height:1.55;padding-bottom:24px">{{.Intro}}</td></tr>
<tr><td style="padding-bottom:24px"><a href="{{.URL}}" style="display:inline-block;background:#f0b93b;color:#14161a;text-decoration:none;font-weight:600;padding:12px 20px;border-radius:8px">{{.Button}}</a></td></tr>
<tr><td style="font-size:13px;line-height:1.5;color:#9a9ca3">{{.Footer}}<br><br>If the button does not work, copy this address into your browser:<br><span style="word-break:break-all">{{.URL}}</span></td></tr>
</table></td></tr></table></body></html>`))

type content struct {
	Intro, Button, Footer, URL string
}

func build(to, subject string, c content) Message {
	var html bytes.Buffer
	// Execute cannot fail here: the template is parsed at init and the data
	// is a flat struct of strings.
	_ = layout.Execute(&html, c)
	text := strings.Join([]string{c.Intro, "", c.Button + ": " + c.URL, "", c.Footer}, "\n")
	return Message{To: to, Subject: subject, Text: text, HTML: html.String()}
}

// ConfirmEmail asks a new account to confirm its address.
func ConfirmEmail(to, url string) Message {
	return build(to, "Confirm your email for After Credits", content{
		Intro:  "Welcome to After Credits. Confirm this email address to finish creating your account.",
		Button: "Confirm email",
		Footer: "This link expires in 24 hours. If you did not create an account, ignore this message.",
		URL:    url,
	})
}

// PasswordReset carries the link that lets its recipient choose a new password.
func PasswordReset(to, url string) Message {
	return build(to, "Reset your After Credits password", content{
		Intro:  "Someone asked to reset the password for this After Credits account.",
		Button: "Choose a new password",
		Footer: "This link expires in 1 hour and works once. If you did not ask for it, ignore this message: your password stays as it is.",
		URL:    url,
	})
}

// GroupInvite invites its recipient to join a group. inviterName and
// groupName are user-supplied.
func GroupInvite(to, inviterName, groupName, url string) Message {
	return build(to, inviterName+" invited you to "+groupName+" on After Credits", content{
		Intro:  inviterName + " invited you to join the group \"" + groupName + "\" on After Credits, a shared watchlist where a group rates and comments on what it watches.",
		Button: "See the invitation",
		Footer: "This invitation expires in 7 days. If you do not know " + inviterName + ", ignore this message.",
		URL:    url,
	})
}
