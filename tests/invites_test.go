package tests

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/lealre/movies-backend/internal/services/groups"
	"github.com/lealre/movies-backend/internal/services/invites"
	"github.com/lealre/movies-backend/internal/services/users"
	"github.com/stretchr/testify/require"
)

func TestInvites(t *testing.T) {
	t.Run("An invited person with an account joins the group", func(t *testing.T) {
		resetDB(t)
		srv, box := newInviteServer(t, nil)
		f := ownerWithGroup(t)
		guest, guestToken := addUser(t, users.NewUserRequest{Username: "guest", Email: "guest@example.com", Password: "testpass"})

		status, invite := sendInvite(t, srv, f.group.Id, f.ownerToken, " Guest@Example.com ")
		require.Equal(t, http.StatusCreated, status)
		require.Equal(t, "guest@example.com", invite.Email)
		require.Equal(t, 1, box.count())
		msg := box.last(t)
		require.Equal(t, "guest@example.com", msg.To)
		require.Contains(t, msg.Text, "Friday Films")
		token := tokenFrom(t, msg)

		status, preview := lookAtInvite(t, srv, token)
		require.Equal(t, http.StatusOK, status)
		require.Equal(t, "pending", preview.Status)
		require.Equal(t, "Friday Films", preview.GroupName)
		require.Equal(t, "owner", preview.InvitedBy)
		require.Equal(t, "g•••@example.com", preview.Email)
		require.False(t, isMember(t, f.group.Id, guest.Id), "looking must not join")

		status, accepted := acceptInvite(t, srv, token, guestToken)
		require.Equal(t, http.StatusOK, status)
		require.Equal(t, f.group.Id, accepted.GroupId)
		require.True(t, isMember(t, f.group.Id, guest.Id))
		require.Empty(t, listInvites(t, srv, f.group.Id, f.ownerToken))
	})

	t.Run("A link works once", func(t *testing.T) {
		resetDB(t)
		srv, box := newInviteServer(t, nil)
		f := ownerWithGroup(t)
		_, guestToken := addUser(t, users.NewUserRequest{Username: "guest", Email: "guest@example.com", Password: "testpass"})
		sendInvite(t, srv, f.group.Id, f.ownerToken, "guest@example.com")
		token := tokenFrom(t, box.last(t))

		status, _ := acceptInvite(t, srv, token, guestToken)
		require.Equal(t, http.StatusOK, status)
		status, _ = acceptInvite(t, srv, token, guestToken)
		require.Equal(t, http.StatusGone, status)
		_, preview := lookAtInvite(t, srv, token)
		require.Equal(t, "accepted", preview.Status)
		require.Empty(t, preview.GroupName, "a used link names nothing")
	})

	t.Run("Accepting needs a session, and the invited address", func(t *testing.T) {
		resetDB(t)
		srv, box := newInviteServer(t, nil)
		f := ownerWithGroup(t)
		other, otherToken := addUser(t, users.NewUserRequest{Username: "other", Email: "other@example.com", Password: "testpass"})
		sendInvite(t, srv, f.group.Id, f.ownerToken, "guest@example.com")
		token := tokenFrom(t, box.last(t))

		status, _ := acceptInvite(t, srv, token, "")
		require.Equal(t, http.StatusUnauthorized, status)
		status, _ = acceptInvite(t, srv, token, otherToken)
		require.Equal(t, http.StatusForbidden, status)
		require.False(t, isMember(t, f.group.Id, other.Id))
		_, preview := lookAtInvite(t, srv, token)
		require.Equal(t, "pending", preview.Status, "a refused attempt must not use the link up")
	})

	t.Run("An expired or cancelled link is refused", func(t *testing.T) {
		resetDB(t)
		noInviteLimits(t)
		srv, box := newInviteServer(t, nil)
		f := ownerWithGroup(t)
		guest, guestToken := addUser(t, users.NewUserRequest{Username: "guest", Email: "guest@example.com", Password: "testpass"})

		sendInvite(t, srv, f.group.Id, f.ownerToken, "guest@example.com")
		expired := tokenFrom(t, box.last(t))
		expireInvites(t)
		_, preview := lookAtInvite(t, srv, expired)
		require.Equal(t, "expired", preview.Status)
		status, _ := acceptInvite(t, srv, expired, guestToken)
		require.Equal(t, http.StatusGone, status)

		// Inviting again refreshes the same invitation with a new link.
		status, again := sendInvite(t, srv, f.group.Id, f.ownerToken, "guest@example.com")
		require.Equal(t, http.StatusCreated, status)
		fresh := tokenFrom(t, box.last(t))
		require.NotEqual(t, expired, fresh)
		status, _ = lookAtInvite(t, srv, expired)
		require.Equal(t, http.StatusNotFound, status, "the old link is dead")

		require.Equal(t, http.StatusOK, call(t, srv, http.MethodDelete, "/groups/"+f.group.Id+"/invites/"+again.Id, f.ownerToken, nil, nil))
		_, preview = lookAtInvite(t, srv, fresh)
		require.Equal(t, "revoked", preview.Status)
		status, _ = acceptInvite(t, srv, fresh, guestToken)
		require.Equal(t, http.StatusGone, status)
		require.False(t, isMember(t, f.group.Id, guest.Id))
	})

	t.Run("Only the owner manages a group's invitations", func(t *testing.T) {
		resetDB(t)
		srv, box := newInviteServer(t, nil)
		f := ownerWithGroup(t)
		member, memberToken := addUser(t, users.NewUserRequest{Username: "member", Email: "member@example.com", Password: "testpass"})
		_, strangerToken := addUser(t, users.NewUserRequest{Username: "stranger", Email: "stranger@example.com", Password: "testpass"})
		addUserToGroup(t, groups.AddUserToGroupRequest{UserId: member.Id}, f.group.Id, f.ownerToken)
		_, invite := sendInvite(t, srv, f.group.Id, f.ownerToken, "guest@example.com")
		before := box.count()

		status, _ := sendInvite(t, srv, f.group.Id, memberToken, "x@example.com")
		require.Equal(t, http.StatusForbidden, status)
		status, _ = sendInvite(t, srv, f.group.Id, strangerToken, "x@example.com")
		require.Equal(t, http.StatusNotFound, status)
		status, _ = sendInvite(t, srv, f.group.Id, "", "x@example.com")
		require.Equal(t, http.StatusUnauthorized, status)
		for _, token := range []string{memberToken, strangerToken} {
			require.NotEqual(t, http.StatusOK, call(t, srv, http.MethodGet, "/groups/"+f.group.Id+"/invites", token, nil, nil))
			require.NotEqual(t, http.StatusOK, call(t, srv, http.MethodDelete, "/groups/"+f.group.Id+"/invites/"+invite.Id, token, nil, nil))
			require.NotEqual(t, http.StatusOK, call(t, srv, http.MethodPost, "/groups/"+f.group.Id+"/invites/"+invite.Id+"/resend", token, nil, nil))
		}
		require.Equal(t, before, box.count())
		require.Len(t, listInvites(t, srv, f.group.Id, f.ownerToken), 1)
	})

	t.Run("An invitation of one group cannot be managed through another", func(t *testing.T) {
		resetDB(t)
		srv, _ := newInviteServer(t, nil)
		f := ownerWithGroup(t)
		_, rivalToken := addUser(t, users.NewUserRequest{Username: "rival", Email: "rival@example.com", Password: "testpass"})
		rivalGroup := createGroup(t, groups.CreateGroupRequest{Name: "Rivals"}, rivalToken)
		_, invite := sendInvite(t, srv, f.group.Id, f.ownerToken, "guest@example.com")

		require.Equal(t, http.StatusNotFound, call(t, srv, http.MethodDelete, "/groups/"+rivalGroup.Id+"/invites/"+invite.Id, rivalToken, nil, nil))
		require.Equal(t, http.StatusNotFound, call(t, srv, http.MethodPost, "/groups/"+rivalGroup.Id+"/invites/"+invite.Id+"/resend", rivalToken, nil, nil))
		require.Len(t, listInvites(t, srv, f.group.Id, f.ownerToken), 1)
	})

	t.Run("Bad addresses are refused and nothing is sent", func(t *testing.T) {
		resetDB(t)
		srv, box := newInviteServer(t, nil)
		f := ownerWithGroup(t)
		for _, bad := range []string{"", "nope", "a@b", "a b@example.com", "a@example.com, c@example.com", "Ana <a@example.com>", "a@example.com\nBcc: x@example.com", strings.Repeat("a", 250) + "@example.com"} {
			status, _ := sendInvite(t, srv, f.group.Id, f.ownerToken, bad)
			require.Equal(t, http.StatusBadRequest, status, bad)
		}
		status, _ := sendInvite(t, srv, f.group.Id, f.ownerToken, "Owner+me@example.com")
		require.Equal(t, http.StatusBadRequest, status, "the owner's own mailbox")
		require.Zero(t, box.count())
	})

	t.Run("One mailbox cannot be flooded", func(t *testing.T) {
		resetDB(t)
		t.Setenv("INVITE_COOLDOWN_MINUTES", "60")
		t.Setenv("INVITE_RECIPIENT_PER_DAY", "2")
		srv, box := newInviteServer(t, nil)
		f := ownerWithGroup(t)
		second := createGroup(t, groups.CreateGroupRequest{Name: "Second"}, f.ownerToken)
		third := createGroup(t, groups.CreateGroupRequest{Name: "Third"}, f.ownerToken)
		_, rivalToken := addUser(t, users.NewUserRequest{Username: "rival", Email: "rival@example.com", Password: "testpass"})
		rivalGroup := createGroup(t, groups.CreateGroupRequest{Name: "Rivals"}, rivalToken)

		status, first := sendInvite(t, srv, f.group.Id, f.ownerToken, "victim@gmail.com")
		require.Equal(t, http.StatusCreated, status)

		// Same group again, by any road: wait.
		status, _ = sendInvite(t, srv, f.group.Id, f.ownerToken, "victim@gmail.com")
		require.Equal(t, http.StatusTooManyRequests, status)
		status, _ = sendInvite(t, srv, f.group.Id, f.ownerToken, "VICTIM+films@gmail.com")
		require.Equal(t, http.StatusTooManyRequests, status, "a +tag is the same mailbox")
		status, _ = sendInvite(t, srv, f.group.Id, f.ownerToken, "v.i.c.tim@googlemail.com")
		require.Equal(t, http.StatusTooManyRequests, status, "Gmail dots are the same mailbox")
		require.Equal(t, http.StatusTooManyRequests, call(t, srv, http.MethodPost, "/groups/"+f.group.Id+"/invites/"+first.Id+"/resend", f.ownerToken, nil, nil))
		// Cancelling does not give the allowance back.
		require.Equal(t, http.StatusOK, call(t, srv, http.MethodDelete, "/groups/"+f.group.Id+"/invites/"+first.Id, f.ownerToken, nil, nil))
		status, _ = sendInvite(t, srv, f.group.Id, f.ownerToken, "victim@gmail.com")
		require.Equal(t, http.StatusTooManyRequests, status)
		require.Equal(t, 1, box.count())

		// Other groups and other senders share the mailbox's daily count.
		status, _ = sendInvite(t, srv, second.Id, f.ownerToken, "victim@gmail.com")
		require.Equal(t, http.StatusCreated, status)
		status, _ = sendInvite(t, srv, third.Id, f.ownerToken, "victim@gmail.com")
		require.Equal(t, http.StatusTooManyRequests, status)
		status, _ = sendInvite(t, srv, rivalGroup.Id, rivalToken, "vic.tim+x@gmail.com")
		require.Equal(t, http.StatusTooManyRequests, status)
		require.Equal(t, 2, box.count())
	})

	t.Run("An account and the whole application have a daily ceiling", func(t *testing.T) {
		resetDB(t)
		noInviteLimits(t)
		t.Setenv("INVITE_SENDER_PER_DAY", "2")
		srv, box := newInviteServer(t, nil)
		f := ownerWithGroup(t)
		for _, to := range []string{"a@example.com", "b@example.com"} {
			status, _ := sendInvite(t, srv, f.group.Id, f.ownerToken, to)
			require.Equal(t, http.StatusCreated, status)
		}
		status, _ := sendInvite(t, srv, f.group.Id, f.ownerToken, "c@example.com")
		require.Equal(t, http.StatusTooManyRequests, status)

		t.Setenv("INVITE_SENDER_PER_DAY", "1000")
		t.Setenv("INVITE_GLOBAL_PER_DAY", "2")
		_, rivalToken := addUser(t, users.NewUserRequest{Username: "rival", Email: "rival@example.com", Password: "testpass"})
		rivalGroup := createGroup(t, groups.CreateGroupRequest{Name: "Rivals"}, rivalToken)
		status, _ = sendInvite(t, srv, rivalGroup.Id, rivalToken, "d@example.com")
		require.Equal(t, http.StatusTooManyRequests, status)
		require.Equal(t, 2, box.count())
	})

	t.Run("A group has a ceiling of open invitations", func(t *testing.T) {
		resetDB(t)
		noInviteLimits(t)
		t.Setenv("MAX_PENDING_INVITES_PER_GROUP", "2")
		srv, _ := newInviteServer(t, nil)
		f := ownerWithGroup(t)
		for _, to := range []string{"a@example.com", "b@example.com"} {
			status, _ := sendInvite(t, srv, f.group.Id, f.ownerToken, to)
			require.Equal(t, http.StatusCreated, status)
		}
		status, _ := sendInvite(t, srv, f.group.Id, f.ownerToken, "c@example.com")
		require.Equal(t, http.StatusTooManyRequests, status)
		status, _ = sendInvite(t, srv, f.group.Id, f.ownerToken, "a@example.com")
		require.Equal(t, http.StatusCreated, status, "sending an open one again is not a new one")
	})

	t.Run("A failed delivery is reported and does not use the allowance up", func(t *testing.T) {
		resetDB(t)
		t.Setenv("INVITE_RECIPIENT_PER_DAY", "1")
		srv, box := newInviteServer(t, nil)
		f := ownerWithGroup(t)
		box.fail = true
		status, _ := sendInvite(t, srv, f.group.Id, f.ownerToken, "guest@example.com")
		require.Equal(t, http.StatusBadGateway, status)
		box.fail = false
		status, _ = sendInvite(t, srv, f.group.Id, f.ownerToken, "guest@example.com")
		require.Equal(t, http.StatusCreated, status)
		require.Equal(t, 1, box.count())
	})

	t.Run("A mailbox can stop invitations, and the owner cannot tell", func(t *testing.T) {
		resetDB(t)
		noInviteLimits(t)
		srv, box := newInviteServer(t, nil)
		f := ownerWithGroup(t)
		_, guestToken := addUser(t, users.NewUserRequest{Username: "guest", Email: "guest@example.com", Password: "testpass"})
		sendInvite(t, srv, f.group.Id, f.ownerToken, "guest@example.com")
		token := tokenFrom(t, box.last(t))
		require.Contains(t, box.last(t).Text, "&stop=1")

		require.Equal(t, http.StatusNotFound, call(t, srv, http.MethodPost, "/invites/stop", "", map[string]string{"token": "not-a-token"}, nil))
		require.Equal(t, http.StatusOK, call(t, srv, http.MethodPost, "/invites/stop", "", map[string]string{"token": token}, nil))
		status, _ := acceptInvite(t, srv, token, guestToken)
		require.Equal(t, http.StatusGone, status, "the waiting invitation is cancelled")

		status, invite := sendInvite(t, srv, f.group.Id, f.ownerToken, "guest+again@example.com")
		require.Equal(t, http.StatusCreated, status, "the owner sees an ordinary success")
		require.Equal(t, "guest+again@example.com", invite.Email)
		require.Len(t, listInvites(t, srv, f.group.Id, f.ownerToken), 1)
		require.Equal(t, 1, box.count(), "and nothing more is sent")
	})

	t.Run("The answer does not reveal whether the address has an account", func(t *testing.T) {
		resetDB(t)
		noInviteLimits(t)
		srv, _ := newInviteServer(t, nil)
		f := ownerWithGroup(t)
		addUser(t, users.NewUserRequest{Username: "known", Email: "known@example.com", Password: "testpass"})

		var known, unknown map[string]any
		require.Equal(t, http.StatusCreated, call(t, srv, http.MethodPost, "/groups/"+f.group.Id+"/invites", f.ownerToken, map[string]string{"email": "known@example.com"}, &known))
		require.Equal(t, http.StatusCreated, call(t, srv, http.MethodPost, "/groups/"+f.group.Id+"/invites", f.ownerToken, map[string]string{"email": "nobody@example.com"}, &unknown))
		keys := func(m map[string]any) []string {
			out := []string{}
			for _, k := range []string{"id", "email", "createdAt", "lastSentAt", "expiresAt", "expired"} {
				if _, ok := m[k]; ok {
					out = append(out, k)
				}
			}
			return out
		}
		require.Equal(t, keys(known), keys(unknown))
		require.Len(t, known, len(unknown))
	})

	t.Run("Only a hash of the link is stored", func(t *testing.T) {
		resetDB(t)
		srv, box := newInviteServer(t, nil)
		f := ownerWithGroup(t)
		sendInvite(t, srv, f.group.Id, f.ownerToken, "guest@example.com")
		token := tokenFrom(t, box.last(t))
		require.GreaterOrEqual(t, len(token), 43)

		var stored string
		require.NoError(t, testPool.QueryRow(context.Background(), `SELECT token_hash FROM group_invites`).Scan(&stored))
		require.NotEqual(t, token, stored)
		require.Equal(t, invites.HashToken(token), stored)
		status, _ := lookAtInvite(t, srv, stored)
		require.Equal(t, http.StatusNotFound, status, "the stored value is not a link")
	})

	t.Run("A deleted group's invitation is dead", func(t *testing.T) {
		resetDB(t)
		srv, box := newInviteServer(t, nil)
		f := ownerWithGroup(t)
		guest, guestToken := addUser(t, users.NewUserRequest{Username: "guest", Email: "guest@example.com", Password: "testpass"})
		sendInvite(t, srv, f.group.Id, f.ownerToken, "guest@example.com")
		token := tokenFrom(t, box.last(t))
		resp := deleteGroupFromApi(t, f.group.Id, f.ownerToken)
		resp.Body.Close()

		status, _ := acceptInvite(t, srv, token, guestToken)
		require.Equal(t, http.StatusGone, status)
		require.False(t, isMember(t, f.group.Id, guest.Id))
	})

	t.Run("Without mail there are no invitations", func(t *testing.T) {
		resetDB(t)
		f := ownerWithGroup(t)
		status := call(t, testServer, http.MethodPost, "/groups/"+f.group.Id+"/invites", f.ownerToken, map[string]string{"email": "guest@example.com"}, nil)
		require.Equal(t, http.StatusNotFound, status)
		var cfg struct {
			Invites bool `json:"invites"`
		}
		require.Equal(t, http.StatusOK, call(t, testServer, http.MethodGet, "/auth/config", "", nil, &cfg))
		require.False(t, cfg.Invites)
		srv, _ := newInviteServer(t, nil)
		require.Equal(t, http.StatusOK, call(t, srv, http.MethodGet, "/auth/config", "", nil, &cfg))
		require.True(t, cfg.Invites)
	})
}

func TestInvitesThroughProvider(t *testing.T) {
	t.Run("A person with no account signs up from the email and joins", func(t *testing.T) {
		resetDB(t)
		p := newFakeProvider(t)
		srv, box := newInviteServer(t, p)
		owner := signedIn(t, srv, p, person{Subject: "sub-owner", Email: "owner@example.com", EmailVerified: true, Username: "owner"})
		var group groups.GroupResponse
		require.Equal(t, http.StatusCreated, call(t, srv, http.MethodPost, "/groups", owner.AccessToken, groups.CreateGroupRequest{Name: "Friday Films"}, &group))
		status, _ := sendInvite(t, srv, group.Id, owner.AccessToken, "new@example.com")
		require.Equal(t, http.StatusCreated, status)
		token := tokenFrom(t, box.last(t))
		require.Equal(t, 1, countUsers(t))

		// The link is opened first, with no session; then the person signs up.
		status, preview := lookAtInvite(t, srv, token)
		require.Equal(t, http.StatusOK, status)
		require.Equal(t, "pending", preview.Status)
		newcomer := signedIn(t, srv, p, person{Subject: "sub-new", Email: "New@Example.com", EmailVerified: true, Username: "newcomer"})

		status, accepted := acceptInvite(t, srv, token, newcomer.AccessToken)
		require.Equal(t, http.StatusOK, status)
		require.Equal(t, group.Id, accepted.GroupId)
		require.True(t, isMember(t, group.Id, newcomer.Id))
	})

	t.Run("Someone else's account cannot use the link", func(t *testing.T) {
		resetDB(t)
		p := newFakeProvider(t)
		srv, box := newInviteServer(t, p)
		owner := signedIn(t, srv, p, person{Subject: "sub-owner", Email: "owner@example.com", EmailVerified: true, Username: "owner"})
		var group groups.GroupResponse
		require.Equal(t, http.StatusCreated, call(t, srv, http.MethodPost, "/groups", owner.AccessToken, groups.CreateGroupRequest{Name: "Friday Films"}, &group))
		sendInvite(t, srv, group.Id, owner.AccessToken, "new@example.com")
		token := tokenFrom(t, box.last(t))

		thief := signedIn(t, srv, p, person{Subject: "sub-thief", Email: "thief@example.com", EmailVerified: true, Username: "thief"})
		status, _ := acceptInvite(t, srv, token, thief.AccessToken)
		require.Equal(t, http.StatusForbidden, status)
		require.False(t, isMember(t, group.Id, thief.Id))
	})
}

func TestAccountUpdateGuards(t *testing.T) {
	t.Run("A body that names a role is refused, and the role does not change", func(t *testing.T) {
		resetDB(t)
		user, token := addUser(t, users.NewUserRequest{Username: "plain", Email: "plain@example.com", Password: "testpass"})
		status := call(t, testServer, http.MethodPatch, "/users/"+user.Id, token, map[string]string{"username": "plain", "role": "admin"}, nil)
		require.Equal(t, http.StatusBadRequest, status)
		require.Equal(t, "user", string(getUserFromDb(t, user.Id).Role))
	})

	t.Run("With a provider, an account cannot claim an address by typing it", func(t *testing.T) {
		resetDB(t)
		p := newFakeProvider(t)
		srv, _ := newInviteServer(t, p)
		squatter := signedIn(t, srv, p, person{Subject: "sub-squat", Email: "squatter@example.com", EmailVerified: true, Username: "squatter"})
		status := call(t, srv, http.MethodPatch, "/users/"+squatter.Id, squatter.AccessToken, map[string]string{"username": "squatter", "email": "victim@example.com"}, nil)
		require.Equal(t, http.StatusForbidden, status)
		require.Equal(t, "squatter@example.com", getUserFromDb(t, squatter.Id).Email)

		// The address's real owner can still sign up.
		victim := signedIn(t, srv, p, person{Subject: "sub-victim", Email: "victim@example.com", EmailVerified: true, Username: "victim"})
		require.NotEqual(t, squatter.Id, victim.Id)
	})
}
