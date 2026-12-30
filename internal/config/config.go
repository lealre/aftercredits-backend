// Package config exposes runtime-tunable settings sourced from environment
// variables, with safe defaults. Values are read on demand (cheap) so they stay
// testable and require no explicit load step.
package config

import (
	"os"
	"strconv"
	"strings"
)

// Pagination defaults (used when the corresponding env var is unset/invalid).
const (
	defaultPageSize    = 20
	defaultMaxPageSize = 100
	defaultSearchLimit = 5
)

// Abuse ceilings (used when the corresponding env var is unset/invalid). These
// bound what one account can create so a free account cannot exhaust the Pi's
// disk. Generous for a family, tiny for an abuser.
const (
	defaultMaxGroupsPerUser  = 25
	defaultMaxTitlesPerGroup = 1000
)

// MaxGroupsPerUser caps how many non-deleted groups one user may own.
// Override with MAX_GROUPS_PER_USER.
func MaxGroupsPerUser() int { return envInt("MAX_GROUPS_PER_USER", defaultMaxGroupsPerUser) }

// MaxTitlesPerGroup caps how many titles one group may hold.
// Override with MAX_TITLES_PER_GROUP.
func MaxTitlesPerGroup() int { return envInt("MAX_TITLES_PER_GROUP", defaultMaxTitlesPerGroup) }

// DefaultPageSize is the page size used when a request omits/zeroes it.
// Override with DEFAULT_PAGE_SIZE.
func DefaultPageSize() int { return envInt("DEFAULT_PAGE_SIZE", defaultPageSize) }

// MaxPageSize caps the page size a client may request. Override with MAX_PAGE_SIZE.
func MaxPageSize() int { return envInt("MAX_PAGE_SIZE", defaultMaxPageSize) }

// DefaultSearchLimit is the title-search result cap when unspecified.
// Override with DEFAULT_SEARCH_LIMIT.
func DefaultSearchLimit() int { return envInt("DEFAULT_SEARCH_LIMIT", defaultSearchLimit) }

// NormalizePageParams applies the pagination policy the settings above define
// to a caller-supplied size/page: an omitted or non-positive size becomes
// DefaultPageSize(), a size above MaxPageSize() is clamped to it, and a
// non-positive page floors to the first page.
//
// It lives here, next to the two settings it enforces, so every paged endpoint
// normalizes identically — the group-titles and titles listings each used to
// carry their own copy, and they drifted in when the clamping ran relative to
// their empty-result early return. It is pure application policy with nothing
// storage-specific in it, so it stays on the service side of the store
// interface (CONVENTIONS §2).
func NormalizePageParams(size, page int) (int, int) {
	if size <= 0 {
		size = DefaultPageSize()
	}
	if maxSize := MaxPageSize(); size > maxSize {
		size = maxSize
	}
	if page <= 0 {
		page = 1
	}
	return size, page
}

// envInt returns a positive integer from the named env var, or def when the var
// is unset, blank, non-numeric, or non-positive.
func envInt(key string, def int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return def
}

// ActivityFeedEnabled reports whether the activity feed is switched on for this
// environment. It defaults to OFF: the feature ships inert, so merging it
// changes nothing in production until it is deliberately enabled.
func ActivityFeedEnabled() bool { return envBool("ACTIVITY_FEED_ENABLED", false) }

func envBool(key string, def bool) bool {
	v, err := strconv.ParseBool(strings.TrimSpace(os.Getenv(key)))
	if err != nil {
		return def
	}
	return v
}

// envString returns the value of the named env var, or def when the var is
// unset or blank. Trimmed, so whitespace does not read as a value.
func envString(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// MetricsEnabled reports whether the metrics listener runs. It defaults to ON.
//
// The listener has no authentication, and the container deployments are what
// keep it out of reach: they never publish its port, and Prometheus scrapes the
// container over the compose network. So it is inert from the network's point
// of view whether or not it is enabled — and a deployment then needs no extra
// configuration to start being scraped.
func MetricsEnabled() bool { return envBool("METRICS_ENABLED", true) }

// MetricsAddr is the address the metrics listener binds. Override with
// METRICS_ADDR. Note this is a separate listener from the API's :8080, so the
// two cannot expose each other.
//
// The default binds every interface. Being unpublished is what keeps that
// harmless in the container deployments; a bare `go run .` is not protected by
// anything, so a non-container run on a shared network should set
// METRICS_ADDR=127.0.0.1:9090.
func MetricsAddr() string { return envString("METRICS_ADDR", ":9090") }

// AppBaseURL is the public address of the web app: where the browser is sent
// after a sign-in, and the base of links sent by mail. No trailing slash.
// Override with APP_BASE_URL.
func AppBaseURL() string {
	return strings.TrimRight(envString("APP_BASE_URL", "http://localhost:8081"), "/")
}

// Invitation limits. Each is a ceiling on emails this application sends on a
// member's say-so to an address that member chose, so each is also a ceiling
// on how far the application can be used to pester someone.

// InviteCooldownMinutes is the wait before one group may email one mailbox
// again. Unlike the ceilings below it may be 0, which means no wait.
func InviteCooldownMinutes() int {
	if v := strings.TrimSpace(os.Getenv("INVITE_COOLDOWN_MINUTES")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return n
		}
	}
	return 60
}

// InviteRecipientPerDay and InviteRecipientPerMonth cap what one mailbox
// receives, from every sender and group together.
func InviteRecipientPerDay() int   { return envInt("INVITE_RECIPIENT_PER_DAY", 3) }
func InviteRecipientPerMonth() int { return envInt("INVITE_RECIPIENT_PER_MONTH", 10) }

// InviteSenderPerDay caps what one account sends.
func InviteSenderPerDay() int { return envInt("INVITE_SENDER_PER_DAY", 20) }

// InviteGlobalPerDay caps what the whole application sends; the mail
// provider's daily allowance is shared with sign-in mail.
func InviteGlobalPerDay() int { return envInt("INVITE_GLOBAL_PER_DAY", 50) }

// MaxPendingInvitesPerGroup caps the invitations one group has open at once.
func MaxPendingInvitesPerGroup() int { return envInt("MAX_PENDING_INVITES_PER_GROUP", 20) }
