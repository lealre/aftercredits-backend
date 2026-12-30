package models

import "time"

const (
	InvitePending  = "pending"
	InviteAccepted = "accepted"
	InviteRevoked  = "revoked"
)

// GroupInvite is an invitation to join a group, sent to an email address.
type GroupInvite struct {
	Id         string
	GroupId    string
	InviterId  string
	Email      string
	EmailKey   string
	Status     string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	LastSentAt time.Time
	// Set only by lookups through the emailed link.
	GroupName       string
	GroupDeleted    bool
	InviterUsername string
}

// InviteSendLimits bounds how many invitation emails may be sent. A zero
// field means that limit is not applied.
type InviteSendLimits struct {
	// Cooldown is the wait before the same group may email the same mailbox again.
	Cooldown time.Duration
	// Per mailbox, counting every sender and every group.
	RecipientPerDay   int
	RecipientPerMonth int
	// Per inviting account.
	SenderPerDay int
	// For the whole application: the mail provider's allowance is shared with
	// everything else that sends mail.
	GlobalPerDay int
}

// InviteSend identifies one reserved invitation email.
type InviteSend struct {
	InviterId string
	GroupId   string
	EmailKey  string
}

// NewInvite is what the store needs to write (or refresh) an invitation.
type NewInvite struct {
	Id        string
	GroupId   string
	InviterId string
	Email     string
	EmailKey  string
	TokenHash string
	ExpiresAt time.Time
}
