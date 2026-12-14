package storage

import (
	"context"
	"errors"
	"testing"
	"time"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/testutil"
)

// Signing out removes the session on the server: a copy of its cookie no longer signs in.
func TestDeleteSessionEndsOnlyThatSession(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, testutil.Database(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if _, err := s.pool.Exec(ctx, `INSERT INTO users(id,username,role) VALUES('alice','alice','user')`); err != nil {
		t.Fatal(err)
	}
	for _, hash := range []string{"signed-out", "other-device"} {
		if err := s.CreateSession(ctx, domain.Session{TokenHash: hash, CSRFToken: "csrf", ExpiresAt: time.Now().Add(time.Hour), User: domain.User{ID: "alice"}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeleteSession(ctx, "signed-out"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSession(ctx, "signed-out"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the session is still valid after signing out: %v", err)
	}
	if _, err := s.GetSession(ctx, "other-device"); err != nil {
		t.Fatalf("signing out ended another session: %v", err)
	}
}
