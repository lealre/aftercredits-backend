package postgres

import (
	"context"

	"github.com/lealre/movies-backend/internal/database"
	"github.com/lealre/movies-backend/internal/models"
	"github.com/lealre/movies-backend/internal/store"
)

func (s *Store) GetUserByOidcSubject(ctx context.Context, subject string) (models.User, error) {
	row, err := s.q.GetUserByOidcSubject(ctx, ptrToText(&subject))
	if err != nil {
		return models.User{}, notFound(err)
	}
	return s.loadUser(ctx, row)
}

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

func (s *Store) LinkUserOidcSubject(ctx context.Context, userId, subject string) error {
	rows, err := s.q.LinkUserOidcSubject(ctx, database.LinkUserOidcSubjectParams{
		ID:          userId,
		OidcSubject: ptrToText(&subject),
	})
	if err != nil {
		if isUniqueViolation(err) {
			return store.ErrDuplicatedRecord
		}
		return err
	}
	if rows == 0 {
		return store.ErrRecordNotFound
	}
	return nil
}

func (s *Store) AddOidcUser(ctx context.Context, user models.User) error {
	err := s.q.CreateOidcUser(ctx, database.CreateOidcUserParams{
		ID:          user.Id,
		Name:        user.Name,
		Email:       user.Email,
		Username:    user.Username,
		CreatedAt:   timeToTimestamptz(user.CreatedAt),
		OidcSubject: ptrToText(user.OidcSubject),
	})
	if err != nil {
		if isUniqueViolation(err) {
			return store.ErrDuplicatedRecord
		}
		return err
	}
	return nil
}
