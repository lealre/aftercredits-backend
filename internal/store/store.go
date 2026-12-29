package store

import (
	"context"
	"time"

	"github.com/lealre/movies-backend/internal/generics"
	"github.com/lealre/movies-backend/internal/models"
)

// Store is the storage-neutral persistence contract. Services and the api
// package depend on this interface (plus internal/models) instead of any
// concrete database implementation, so the underlying store can be swapped
// (e.g. Postgres) without touching business logic.
//
// Every method here is one that services/api actually call — grouped by entity
// below. Helpers internal to a particular implementation are intentionally
// excluded.
type Store interface {
	// ----- Users -----

	GetUserById(ctx context.Context, id string) (models.User, error)
	GetUserByUsernameOrEmail(ctx context.Context, username, email string) (models.User, error)
	GetAllUsers(ctx context.Context) ([]models.User, error)
	UserExists(ctx context.Context, id string) (bool, error)
	UserExistsByUsernameOrEmail(ctx context.Context, username, email string) (bool, error)
	AdminExists(ctx context.Context) (bool, error)
	AddUser(ctx context.Context, user models.User) error
	DeleteUserById(ctx context.Context, id string) error
	UpdateUserPassword(ctx context.Context, id, passwordHash string) error
	IncrementUserTokenVersion(ctx context.Context, id string) error
	SetUserActive(ctx context.Context, id string, active bool) error
	UpdateUserInfo(ctx context.Context, id string, user models.User) (models.User, error)
	UpdateUserLastLoginAt(ctx context.Context, userId string) (models.User, error)
	UpdateUserGroup(ctx context.Context, userId string, groupId string) (models.User, error)
	RemoveGroupFromUser(ctx context.Context, userId, groupId string) error

	// ----- Account email flows -----

	// GetUserByEmail matches case-insensitively and never matches an empty
	// address.
	GetUserByEmail(ctx context.Context, email string) (models.User, error)
	UsernameExists(ctx context.Context, username string) (bool, error)
	MarkUserEmailVerified(ctx context.Context, id string) error
	// ReplaceAccountToken stores token and retires the user's earlier unused
	// tokens of the same purpose, so only the most recent link works.
	ReplaceAccountToken(ctx context.Context, token models.AccountToken) error
	// ConsumeAccountToken marks an unused, unexpired token as used and returns
	// its user id. It returns ErrRecordNotFound for anything else, and of two
	// concurrent calls with the same token exactly one succeeds.
	ConsumeAccountToken(ctx context.Context, tokenHash string, purpose models.AccountTokenPurpose) (string, error)
	CountAccountTokensSince(ctx context.Context, userId string, purpose models.AccountTokenPurpose, since time.Time) (int64, error)

	// ----- Titles -----

	GetTitleById(ctx context.Context, id string) (models.Title, error)
	AddTitle(ctx context.Context, title models.Title) error
	DeleteTitle(ctx context.Context, id string) (bool, error)
	GetTitlesPage(ctx context.Context, orderBy string, ascending *bool, size, page int) ([]models.Title, int64, error)
	TitleExists(ctx context.Context, id string) (bool, error)
	UserCanAccessTitle(ctx context.Context, titleId, userId string) (bool, error)

	// ----- Ratings -----
	//
	// A rating is a group-scoped fact keyed by (userId, titleId, groupId), so
	// every read that is not addressed by the rating's own id takes a groupId.
	// AddRating and UpdateRating carry it on the models.UserRating itself.

	AddRating(ctx context.Context, rating models.UserRating) (models.UserRating, error)
	GetRatingsByTitleId(ctx context.Context, titleId, groupId string) ([]models.UserRating, error)
	GetRatingById(ctx context.Context, ratingId, userId string) (models.UserRating, error)
	GetRatingByUserIdAndTitleId(ctx context.Context, userId, titleId, groupId string) (models.UserRating, error)
	UpdateRating(ctx context.Context, rating models.UserRating, userId string) (models.UserRating, error)
	GetRatingsByTitleIds(ctx context.Context, titleIds []string, groupId string) ([]models.UserRating, error)
	DeleteRating(ctx context.Context, ratingId, userId string) (int64, error)

	// ----- Comments -----
	//
	// Group-scoped on the same terms as ratings.

	GetCommentsByTitleId(ctx context.Context, titleId, groupId string) ([]models.Comment, error)
	GetUserCommentByTitleId(ctx context.Context, titleId, userId, groupId string) (models.Comment, error)
	GetCommentById(ctx context.Context, commentId string, userId string) (models.Comment, error)
	AddComment(ctx context.Context, comment models.Comment) (models.Comment, error)
	UpdateComment(ctx context.Context, comment models.Comment, userId string) (models.Comment, error)
	DeleteComment(ctx context.Context, commentId, userId, groupId string) (int64, error)

	// ----- Groups -----

	CreateGroup(ctx context.Context, group models.Group) (models.Group, error)
	CountOwnedGroups(ctx context.Context, ownerId string) (int64, error)
	CountGroupTitleEntries(ctx context.Context, groupId string) (int64, error)
	GroupExists(ctx context.Context, groupId, userId string) (bool, error)
	GroupContainsTitle(ctx context.Context, groupId, titleId, userId string) (bool, error)
	GetGroupById(ctx context.Context, groupId, userId string) (models.Group, error)
	AddUserToGroup(ctx context.Context, groupId, ownerId, userToAddId string) error
	GetUsersFromGroup(ctx context.Context, groupId, userId string) ([]models.User, error)
	AddNewGroupTitle(ctx context.Context, groupId, titleId, addedBy string) error
	UpdateGroupTitleWatchedForMovie(ctx context.Context, groupId string, titleId string, watched *bool, watchedAt *generics.FlexibleDate, userId string) (*models.GroupTitleItem, error)
	UpdateGroupTitleWatchedForTVSeries(ctx context.Context, groupId string, titleId string, watched *bool, watchedAt *generics.FlexibleDate, season int, userId string) (*models.GroupTitleItem, error)
	UpdateGroupInfo(ctx context.Context, groupId, name, description string) error
	SoftDeleteGroup(ctx context.Context, groupId string) error
	RemoveUserFromGroup(ctx context.Context, groupId, userId string) error
	RemoveTitleFromGroup(ctx context.Context, groupId, titleId, userId string) error
	GetGroupTitlesPage(ctx context.Context, groupId string, watched *bool, titleTypes []string, orderBy string, ascending *bool, size, page int) ([]models.GroupPagedTitle, int64, error)
	GetGroupTitle(ctx context.Context, groupId, titleId string) (models.GroupPagedTitle, error)
	GroupHasTitleEntries(ctx context.Context, groupId string, watched *bool, titleTypes []string) (bool, error)

	// ----- ActivityEvents -----

	InsertActivityEvents(ctx context.Context, events []models.ActivityEvent) error
	GetActivityFeed(ctx context.Context, userId string, before *int64, limit int) ([]models.ActivityEvent, error)
	GetActivityEventById(ctx context.Context, id string) (models.ActivityEvent, error)
	GetActivityUnreadCount(ctx context.Context, userId string) (int64, error)
	MarkActivityEventRead(ctx context.Context, userId, eventId string) error
	MarkAllActivityEventsRead(ctx context.Context, userId string) error
}

// ActivityListener is the optional push half of the storage contract: a store
// that can tell this process about events as they are committed, instead of
// only answering reads. ListenActivity blocks until ctx is cancelled, calling
// publish once per committed event.
//
// It is kept out of Store on purpose. Every method there is one that
// services/api call on every store; this one is called once at startup, by the
// server, and only when the activity feed is switched on. A store that cannot
// push is not broken — the feed still works and clients still see every event
// on their next snapshot — so the server type-asserts for this and carries on
// without it, rather than the interface forcing every implementation to have
// one.
type ActivityListener interface {
	ListenActivity(ctx context.Context, publish func(models.ActivityEvent)) error
}
