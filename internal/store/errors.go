// Package store defines the storage-neutral persistence interface and the
// sentinel errors its implementations return, so services depend on the
// contract rather than on any concrete database.
package store

import "errors"

var (
	ErrRecordNotFound   = errors.New("record not found in the database")
	ErrDuplicatedRecord = errors.New("duplicated record not allowed")

	// Why ReserveInviteSend refused.
	ErrInviteOptedOut       = errors.New("the mailbox asked for no more invitations")
	ErrInviteCooldown       = errors.New("this group emailed this mailbox too recently")
	ErrInviteRecipientLimit = errors.New("the mailbox has been sent too many invitations")
	ErrInviteSenderLimit    = errors.New("the account has sent too many invitations")
	ErrInviteGlobalLimit    = errors.New("the application has sent too many invitations")
)
