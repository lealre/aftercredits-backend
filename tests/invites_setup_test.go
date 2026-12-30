package tests

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"sync"
	"testing"

	"github.com/lealre/movies-backend/internal/mail"
	"github.com/lealre/movies-backend/internal/metrics"
	"github.com/lealre/movies-backend/internal/oidcauth"
	"github.com/lealre/movies-backend/internal/server"
	"github.com/lealre/movies-backend/internal/services/groups"
	"github.com/lealre/movies-backend/internal/services/invites"
	"github.com/lealre/movies-backend/internal/services/users"
	"github.com/stretchr/testify/require"
)

const inviteAppBase = "https://app.test"

// outbox is a mail.Sender that keeps what it was asked to send.
type outbox struct {
	mu   sync.Mutex
	sent []mail.Message
	fail bool
}

func (o *outbox) Send(_ context.Context, msg mail.Message) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.fail {
		return errors.New("provider is down")
	}
	o.sent = append(o.sent, msg)
	return nil
}

func (o *outbox) count() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.sent)
}

func (o *outbox) last(t *testing.T) mail.Message {
	t.Helper()
	o.mu.Lock()
	defer o.mu.Unlock()
	require.NotEmpty(t, o.sent, "no mail was sent")
	return o.sent[len(o.sent)-1]
}

var inviteLink = regexp.MustCompile(`https://app\.test/invite#t=([A-Za-z0-9_-]+)`)

// tokenFrom pulls the invitation secret out of a sent message.
func tokenFrom(t *testing.T, msg mail.Message) string {
	t.Helper()
	m := inviteLink.FindStringSubmatch(msg.Text)
	require.NotNil(t, m, "no invitation link in the message")
	token, err := url.QueryUnescape(m[1])
	require.NoError(t, err)
	return token
}

// newInviteServer is an application server with mail on, over the shared
// database. With a provider it also signs people in through it.
func newInviteServer(t *testing.T, p *fakeProvider) (*httptest.Server, *outbox) {
	t.Helper()
	box := &outbox{}
	opts := []server.Option{server.WithMail(box, inviteAppBase)}
	if p != nil {
		cfg := oidcauth.Config{
			Issuer: p.srv.URL, ClientID: oidcClientID, ClientSecret: oidcClientSecret,
			RedirectURL: oidcAppBase + "/api/auth/callback",
		}
		opts = []server.Option{server.WithOIDC(cfg, oidcAppBase), server.WithMail(box, inviteAppBase)}
	}
	srv := httptest.NewServer(server.NewServerWithProvider(t.Context(), testStore, newFakeTitleProvider(),
		"test-secret", metrics.New(nil), opts...))
	t.Cleanup(srv.Close)
	return srv, box
}

// call sends a JSON request and decodes the answer into out when it is given.
func call(t *testing.T, srv *httptest.Server, method, path, token string, body, out any) int {
	t.Helper()
	var reader *http.Request
	var err error
	if body != nil {
		reader, err = http.NewRequest(method, srv.URL+path, jsonBody(t, body))
	} else {
		reader, err = http.NewRequest(method, srv.URL+path, nil)
	}
	require.NoError(t, err)
	if token != "" {
		reader.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(reader)
	require.NoError(t, err)
	defer resp.Body.Close()
	if out != nil {
		require.NoError(t, json.NewDecoder(resp.Body).Decode(out))
	}
	return resp.StatusCode
}

func sendInvite(t *testing.T, srv *httptest.Server, groupId, token, email string) (int, invites.Invite) {
	t.Helper()
	var out invites.Invite
	status := call(t, srv, http.MethodPost, "/groups/"+groupId+"/invites", token, map[string]string{"email": email}, &out)
	return status, out
}

func listInvites(t *testing.T, srv *httptest.Server, groupId, token string) []invites.Invite {
	t.Helper()
	var out []invites.Invite
	require.Equal(t, http.StatusOK, call(t, srv, http.MethodGet, "/groups/"+groupId+"/invites", token, nil, &out))
	return out
}

func lookAtInvite(t *testing.T, srv *httptest.Server, token string) (int, invites.Preview) {
	t.Helper()
	var out invites.Preview
	status := call(t, srv, http.MethodPost, "/invites/look", "", map[string]string{"token": token}, &out)
	return status, out
}

func acceptInvite(t *testing.T, srv *httptest.Server, inviteToken, userToken string) (int, invites.Accepted) {
	t.Helper()
	var out invites.Accepted
	status := call(t, srv, http.MethodPost, "/invites/accept", userToken, map[string]string{"token": inviteToken}, &out)
	return status, out
}

type inviteFixture struct {
	owner      users.UserResponse
	ownerToken string
	group      groups.GroupResponse
}

// ownerWithGroup seeds an owner and one group of theirs.
func ownerWithGroup(t *testing.T) inviteFixture {
	t.Helper()
	owner, token := addUser(t, users.NewUserRequest{Username: "owner", Email: "owner@example.com", Password: "testpass", Name: "Owner"})
	group := createGroup(t, groups.CreateGroupRequest{Name: "Friday Films"}, token)
	return inviteFixture{owner: owner, ownerToken: token, group: group}
}

// noInviteLimits lifts the limits a test is not about, so it can send freely.
func noInviteLimits(t *testing.T) {
	t.Helper()
	t.Setenv("INVITE_COOLDOWN_MINUTES", "0")
	for _, k := range []string{"INVITE_RECIPIENT_PER_DAY", "INVITE_RECIPIENT_PER_MONTH", "INVITE_SENDER_PER_DAY", "INVITE_GLOBAL_PER_DAY"} {
		t.Setenv(k, "1000")
	}
}

func isMember(t *testing.T, groupId, userId string) bool {
	t.Helper()
	for _, id := range getGroup(t, groupId).Users {
		if id == userId {
			return true
		}
	}
	return false
}

func expireInvites(t *testing.T) {
	t.Helper()
	_, err := testPool.Exec(context.Background(), `UPDATE group_invites SET expires_at = now() - interval '1 minute'`)
	require.NoError(t, err)
}
