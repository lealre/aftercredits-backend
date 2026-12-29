package models

import "time"

type UserRole string

const (
	RoleUser  UserRole = "user"
	RoleAdmin UserRole = "admin"
)

type User struct {
	Id           string
	Name         string
	Email        string
	Username     string
	PasswordHash string
	AvatarURL    *string
	Groups       []string
	Role         UserRole
	IsActive     bool
	TokenVersion int
	LastLoginAt  *time.Time
	// OidcSubject is the identity provider's stable id for this person, nil
	// when the account has never signed in through the provider.
	OidcSubject *string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}
