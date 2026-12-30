package postgres

import (
	"context"
	"time"

	"github.com/lealre/movies-backend/internal/database"
	"github.com/lealre/movies-backend/internal/models"
	"github.com/lealre/movies-backend/internal/store"
)

func inviteRowToModel(r database.GroupInvite) models.GroupInvite {
	return models.GroupInvite{
		Id: r.ID, GroupId: r.GroupID, InviterId: r.InviterID, Email: r.Email, EmailKey: r.EmailKey,
		Status: r.Status, CreatedAt: r.CreatedAt.Time, ExpiresAt: r.ExpiresAt.Time, LastSentAt: r.LastSentAt.Time,
	}
}

// ReserveInviteSend counts and inserts under advisory locks, so concurrent
// requests cannot each pass a limit that only one of them fits under. The
// locks are always taken in the same order (application, mailbox, sender).
func (s *Store) ReserveInviteSend(ctx context.Context, send models.InviteSend, limits models.InviteSendLimits) (int64, error) {
	var id int64
	err := s.inTx(ctx, func(q *database.Queries) error {
		for _, key := range []string{"invites:all", "invites:to:" + send.EmailKey, "invites:from:" + send.InviterId} {
			if err := q.LockInviteKey(ctx, key); err != nil {
				return err
			}
		}
		out, err := q.InviteOptedOut(ctx, send.EmailKey)
		if err != nil {
			return err
		}
		if out {
			return store.ErrInviteOptedOut
		}

		now := time.Now()
		since := func(d time.Duration) (t time.Time) { return now.Add(-d) }
		day, month := 24*time.Hour, 30*24*time.Hour

		if limits.Cooldown > 0 {
			n, err := q.CountInviteSendsToKeyFromGroupSince(ctx, database.CountInviteSendsToKeyFromGroupSinceParams{
				EmailKey: send.EmailKey, GroupID: send.GroupId, SentAt: timeToTimestamptz(since(limits.Cooldown)),
			})
			if err != nil {
				return err
			}
			if n > 0 {
				return store.ErrInviteCooldown
			}
		}
		toKey := func(window time.Duration) (int64, error) {
			return q.CountInviteSendsToKeySince(ctx, database.CountInviteSendsToKeySinceParams{
				EmailKey: send.EmailKey, SentAt: timeToTimestamptz(since(window)),
			})
		}
		if limits.RecipientPerDay > 0 {
			n, err := toKey(day)
			if err != nil {
				return err
			}
			if n >= int64(limits.RecipientPerDay) {
				return store.ErrInviteRecipientLimit
			}
		}
		if limits.RecipientPerMonth > 0 {
			n, err := toKey(month)
			if err != nil {
				return err
			}
			if n >= int64(limits.RecipientPerMonth) {
				return store.ErrInviteRecipientLimit
			}
		}
		if limits.SenderPerDay > 0 {
			n, err := q.CountInviteSendsByInviterSince(ctx, database.CountInviteSendsByInviterSinceParams{
				InviterID: send.InviterId, SentAt: timeToTimestamptz(since(day)),
			})
			if err != nil {
				return err
			}
			if n >= int64(limits.SenderPerDay) {
				return store.ErrInviteSenderLimit
			}
		}
		if limits.GlobalPerDay > 0 {
			n, err := q.CountInviteSendsSince(ctx, timeToTimestamptz(since(day)))
			if err != nil {
				return err
			}
			if n >= int64(limits.GlobalPerDay) {
				return store.ErrInviteGlobalLimit
			}
		}

		id, err = q.InsertInviteSend(ctx, database.InsertInviteSendParams{
			InviterID: send.InviterId, GroupID: send.GroupId, EmailKey: send.EmailKey,
		})
		return err
	})
	return id, err
}

func (s *Store) ReleaseInviteSend(ctx context.Context, id int64) error {
	return s.q.DeleteInviteSend(ctx, id)
}

func (s *Store) UpsertPendingInvite(ctx context.Context, invite models.NewInvite) (models.GroupInvite, error) {
	row, err := s.q.UpsertPendingInvite(ctx, database.UpsertPendingInviteParams{
		ID: invite.Id, GroupID: invite.GroupId, InviterID: invite.InviterId, Email: invite.Email,
		EmailKey: invite.EmailKey, TokenHash: invite.TokenHash, ExpiresAt: timeToTimestamptz(invite.ExpiresAt),
	})
	if err != nil {
		return models.GroupInvite{}, err
	}
	return inviteRowToModel(row), nil
}

func (s *Store) CountPendingInvites(ctx context.Context, groupId string) (int64, error) {
	return s.q.CountPendingInvitesForGroup(ctx, groupId)
}

func (s *Store) ListPendingInvites(ctx context.Context, groupId string) ([]models.GroupInvite, error) {
	rows, err := s.q.ListPendingInvitesForGroup(ctx, groupId)
	if err != nil {
		return nil, err
	}
	out := make([]models.GroupInvite, 0, len(rows))
	for _, r := range rows {
		out = append(out, inviteRowToModel(r))
	}
	return out, nil
}

func (s *Store) GetInviteForGroup(ctx context.Context, inviteId, groupId string) (models.GroupInvite, error) {
	row, err := s.q.GetInviteByIdForGroup(ctx, database.GetInviteByIdForGroupParams{ID: inviteId, GroupID: groupId})
	if err != nil {
		return models.GroupInvite{}, notFound(err)
	}
	return inviteRowToModel(row), nil
}

func (s *Store) GetInviteByTokenHash(ctx context.Context, tokenHash string) (models.GroupInvite, error) {
	r, err := s.q.GetInviteByTokenHash(ctx, tokenHash)
	if err != nil {
		return models.GroupInvite{}, notFound(err)
	}
	return models.GroupInvite{
		Id: r.ID, GroupId: r.GroupID, InviterId: r.InviterID, Email: r.Email, EmailKey: r.EmailKey,
		Status: r.Status, CreatedAt: r.CreatedAt.Time, ExpiresAt: r.ExpiresAt.Time, LastSentAt: r.LastSentAt.Time,
		GroupName: r.GroupName, GroupDeleted: r.GroupDeleted, InviterUsername: r.InviterUsername,
	}, nil
}

func (s *Store) RevokeInvite(ctx context.Context, inviteId, groupId string) error {
	rows, err := s.q.RevokeInvite(ctx, database.RevokeInviteParams{ID: inviteId, GroupID: groupId})
	if err != nil {
		return err
	}
	if rows == 0 {
		return store.ErrRecordNotFound
	}
	return nil
}

func (s *Store) AcceptInvite(ctx context.Context, inviteId, userId string) (string, error) {
	var groupId string
	err := s.inTx(ctx, func(q *database.Queries) error {
		var err error
		groupId, err = q.AcceptInvite(ctx, database.AcceptInviteParams{ID: inviteId, AcceptedBy: ptrToText(&userId)})
		if err != nil {
			return notFound(err)
		}
		if err := q.AddGroupMember(ctx, database.AddGroupMemberParams{GroupID: groupId, UserID: userId}); err != nil {
			return err
		}
		return q.TouchGroup(ctx, groupId)
	})
	return groupId, err
}

func (s *Store) OptOutOfInvites(ctx context.Context, emailKey string) error {
	return s.inTx(ctx, func(q *database.Queries) error {
		if err := q.InsertInviteOptOut(ctx, emailKey); err != nil {
			return err
		}
		return q.RevokePendingInvitesForKey(ctx, emailKey)
	})
}
