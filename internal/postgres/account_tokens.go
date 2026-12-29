package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/lealre/movies-backend/internal/database"
	"github.com/lealre/movies-backend/internal/models"
	"github.com/lealre/movies-backend/internal/store"
)

func (s *Store) GetUserByEmail(ctx context.Context, email string) (models.User, error) {
	row, err := s.q.GetUserByEmail(ctx, email)
	if err != nil {
		return models.User{}, notFound(err)
	}
	return s.loadUser(ctx, row)
}

func (s *Store) UsernameExists(ctx context.Context, username string) (bool, error) {
	return s.q.UsernameExists(ctx, username)
}

func (s *Store) MarkUserEmailVerified(ctx context.Context, id string) error {
	rows, err := s.q.MarkUserEmailVerified(ctx, id)
	if err != nil {
		return err
	}
	if rows == 0 {
		return store.ErrRecordNotFound
	}
	return nil
}

// ReplaceAccountToken retires the user's unused tokens of the same purpose and
// inserts the new one in a single transaction, so there is never a moment with
// two working links or with none.
func (s *Store) ReplaceAccountToken(ctx context.Context, token models.AccountToken) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if err := q.RetireUnusedAccountTokens(ctx, database.RetireUnusedAccountTokensParams{
			UserID:  token.UserId,
			Purpose: string(token.Purpose),
		}); err != nil {
			return err
		}
		return q.CreateAccountToken(ctx, database.CreateAccountTokenParams{
			ID:        token.Id,
			UserID:    token.UserId,
			Purpose:   string(token.Purpose),
			TokenHash: token.TokenHash,
			ExpiresAt: timeToTimestamptz(token.ExpiresAt),
			CreatedAt: timeToTimestamptz(token.CreatedAt),
		})
	})
}

func (s *Store) ConsumeAccountToken(ctx context.Context, tokenHash string, purpose models.AccountTokenPurpose) (string, error) {
	userId, err := s.q.ConsumeAccountToken(ctx, database.ConsumeAccountTokenParams{
		TokenHash: tokenHash,
		Purpose:   string(purpose),
	})
	if err != nil {
		return "", notFound(err)
	}
	return userId, nil
}

func (s *Store) CountAccountTokensSince(ctx context.Context, userId string, purpose models.AccountTokenPurpose, since time.Time) (int64, error) {
	return s.q.CountAccountTokensSince(ctx, database.CountAccountTokensSinceParams{
		UserID:    userId,
		Purpose:   string(purpose),
		CreatedAt: timeToTimestamptz(since),
	})
}
