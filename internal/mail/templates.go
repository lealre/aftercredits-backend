package mail

import (
	"bytes"
	"html/template"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Messages share one layout. Every value that came from a user
// (a name, a group name) goes through html/template, so it is escaped in the
// HTML part; the text part is plain text and needs no escaping.
var layout = template.Must(template.New("layout").Parse(`<!doctype html>
<html><body style="margin:0;padding:24px;background:#0f1115;font-family:-apple-system,Segoe UI,Roboto,sans-serif;color:#e8e8ea">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0"><tr><td align="center">
<table role="presentation" width="480" cellpadding="0" cellspacing="0" style="max-width:480px;background:#181b22;border-radius:12px;padding:32px">
<tr><td style="font-size:18px;font-weight:600;padding-bottom:16px;color:#efc139">After Credits</td></tr>
<tr><td style="font-size:15px;line-height:1.55;padding-bottom:24px">{{.Intro}}</td></tr>
<tr><td style="padding-bottom:24px"><a href="{{.URL}}" style="display:inline-block;background:#5b8def;color:#0f1218;text-decoration:none;font-weight:600;padding:12px 20px;border-radius:8px">{{.Button}}</a></td></tr>
<tr><td style="font-size:13px;line-height:1.5;color:#9a9ca3">{{.Footer}}<br><br>If the button does not work, copy this address into your browser:<br><span style="word-break:break-all">{{.URL}}</span>{{if .StopURL}}<br><br>Do not want invitations from After Credits? <a href="{{.StopURL}}" style="color:#9a9ca3">Stop them for this address</a>.{{end}}</td></tr>
</table></td></tr></table></body></html>`))

type content struct {
	Intro, Button, Footer, URL string
	// StopURL, when set, adds the line that lets the recipient refuse all
	// further messages of this kind.
	StopURL string
}

func build(to, subject string, c content) Message {
	var html bytes.Buffer
	// Execute cannot fail here: the template is parsed at init and the data
	// is a flat struct of strings.
	_ = layout.Execute(&html, c)
	lines := []string{c.Intro, "", c.Button + ": " + c.URL, "", c.Footer}
	if c.StopURL != "" {
		lines = append(lines, "", "Stop invitations to this address: "+c.StopURL)
	}
	text := strings.Join(lines, "\n")
	return Message{To: to, Subject: subject, Text: text, HTML: html.String()}
}

// A name longer than this, or one that reads as a web address, is left out of
// the message. An invitation is sent to an address its sender chose, with text
// its sender chose: without this it is a way to make this application deliver
// someone's advertisement or lure under its own name.
const maxNameLen = 40

var looksLikeLink = regexp.MustCompile(`(?i)://|www\.|[\pL\pN]\.[\pL]{2,}|@`)

// safeName returns name tidied for use in a message, or "" when it must not
// be used.
func safeName(name string) string {
	// Invisible format characters (zero-width spaces and the like) are
	// dropped first: they are how an address is hidden from the check below.
	name = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, name)
	name = strings.Join(strings.FieldsFunc(name, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	if name == "" || utf8.RuneCountInString(name) > maxNameLen || looksLikeLink.MatchString(name) {
		return ""
	}
	return name
}

// GroupInvite invites its recipient to join a group. inviterName and
// groupName are user-supplied: neither appears in the subject, and each
// appears in the body only when safeName accepts it. stopURL is where the
// recipient refuses all further invitations.
func GroupInvite(to, inviterName, groupName, url, stopURL string) Message {
	who, known := safeName(inviterName), "them"
	if who == "" {
		who, known = "Someone", "who sent it"
	}
	group := "a group"
	if g := safeName(groupName); g != "" {
		group = "the group \"" + g + "\""
	}
	return build(to, "You have been invited to a group on After Credits", content{
		Intro:   who + " invited you to join " + group + " on After Credits, a shared watchlist where a group rates and comments on what it watches.",
		Button:  "See the invitation",
		Footer:  "This invitation expires in 7 days. If you do not know " + known + ", ignore this message.",
		URL:     url,
		StopURL: stopURL,
	})
}
