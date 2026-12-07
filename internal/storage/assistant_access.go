package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

var ErrInvalidAssistantAccess = errors.New("invalid assistant access")

// AssistantAccess is who may chat with Angelo besides the administrators, who always may:
// everyone, or only the users in UserIDs.
type AssistantAccess struct {
	Everyone bool     `json:"everyone"`
	UserIDs  []string `json:"userIds"`
}

func (s *Store) AssistantAccess(ctx context.Context) (AssistantAccess, error) {
	access := AssistantAccess{Everyone: true, UserIDs: []string{}}
	err := s.pool.QueryRow(ctx, `SELECT everyone FROM assistant_access WHERE id=1`).Scan(&access.Everyone)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return access, err
	}
	rows, err := s.pool.Query(ctx, `SELECT user_id FROM assistant_users ORDER BY user_id`)
	if err != nil {
		return access, err
	}
	access.UserIDs, err = pgx.CollectRows(rows, pgx.RowTo[string])
	return access, err
}

// SaveAssistantAccess keeps the users chosen only when not everyone may chat: they must be
// distinct, enabled users who are not administrators.
func (s *Store) SaveAssistantAccess(ctx context.Context, access AssistantAccess) error {
	if access.Everyone {
		access.UserIDs = nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var count int
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM users WHERE id=ANY($1) AND enabled AND role<>'admin'`, access.UserIDs).Scan(&count); err != nil {
		return err
	}
	if count != len(access.UserIDs) {
		return fmt.Errorf("%w: choose distinct enabled users who are not administrators", ErrInvalidAssistantAccess)
	}
	if _, err = tx.Exec(ctx, `INSERT INTO assistant_access(id,everyone) VALUES(1,$1) ON CONFLICT(id) DO UPDATE SET everyone=excluded.everyone,updated_at=now()`, access.Everyone); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM assistant_users`); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO assistant_users(user_id) SELECT unnest($1::text[])`, access.UserIDs); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// AssistantAllowed tells whether a user who is not an administrator may chat with Angelo.
func (s *Store) AssistantAllowed(ctx context.Context, userID string) (bool, error) {
	var allowed bool
	err := s.pool.QueryRow(ctx, `SELECT coalesce((SELECT everyone FROM assistant_access WHERE id=1),true) OR EXISTS(SELECT 1 FROM assistant_users WHERE user_id=$1)`, userID).Scan(&allowed)
	return allowed, err
}
