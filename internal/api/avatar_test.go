package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"kubephos.dev/kubephos/internal/domain"
)

func TestPeopleChangeOnlyTheirOwnAvatarToADrawnSeedOrTheInitial(t *testing.T) {
	s, pool := transferServer(t, "")
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO users(id,username,role) VALUES('alice','alice','user'),('bob','bob','user')`); err != nil {
		t.Fatal(err)
	}
	save := func(user, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("PUT", "/api/v1/account/avatar", strings.NewReader(body))
		r = r.WithContext(context.WithValue(r.Context(), authenticatedUserKey{}, domain.User{ID: user, Role: "user"}))
		w := httptest.NewRecorder()
		s.updateAvatar(w, r)
		return w
	}
	avatar := func(user string) string {
		t.Helper()
		value, err := s.store.GetUserByID(ctx, user)
		if err != nil {
			t.Fatal(err)
		}
		return value.Avatar
	}
	if w := save("alice", `{"avatar":"0123456789abcdef"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"avatar":"0123456789abcdef"`) {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	if avatar("alice") != "0123456789abcdef" || avatar("bob") != "" {
		t.Fatal("the avatar was not kept for its owner alone")
	}
	for _, body := range []string{`{"avatar":"https://example.com/a.png"}`, `{"avatar":"0123456789ABCDEF"}`, `{"avatar":"<svg onload=x>"}`, `{"avatar":"0123"}`, `not json`} {
		if w := save("alice", body); w.Code != 400 {
			t.Fatalf("%s was accepted: %d", body, w.Code)
		}
	}
	if avatar("alice") != "0123456789abcdef" {
		t.Fatal("an invalid avatar replaced the saved one")
	}
	if w := save("alice", `{"avatar":""}`); w.Code != 200 || avatar("alice") != "" {
		t.Fatalf("the initial was not restored: %d", w.Code)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET avatar='not a seed' WHERE id='bob'`); err == nil {
		t.Fatal("the database accepted an avatar that is not a seed")
	}
}

// Through the sign-in checks: a person who is not an administrator may change their own
// avatar, only signed in and with the security token of the session.
func TestAvatarChangeNeedsASessionAndItsSecurityTokenButNoAdministrator(t *testing.T) {
	s, pool := transferServer(t, "")
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO users(id,username,role) VALUES('alice','alice','user')`); err != nil {
		t.Fatal(err)
	}
	token := "alice" + strings.Repeat("-session", 6)
	if err := s.store.CreateSession(ctx, domain.Session{TokenHash: tokenHash(token), CSRFToken: "csrf", User: domain.User{ID: "alice"}, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	handler := s.authenticate(http.HandlerFunc(s.updateAvatar))
	for _, test := range []struct {
		name, token, csrf string
		status            int
	}{
		{"signed out", "", "", 401},
		{"without the security token", token, "", 403},
		{"with a wrong security token", token, "other", 403},
		{"signed in", token, "csrf", 200},
	} {
		r := httptest.NewRequest("PUT", "/api/v1/account/avatar", strings.NewReader(`{"avatar":"0123456789abcdef"}`))
		if test.token != "" {
			r.AddCookie(&http.Cookie{Name: sessionCookie, Value: test.token})
		}
		r.Header.Set("X-CSRF-Token", test.csrf)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != test.status {
			t.Fatalf("%s: %d %s", test.name, w.Code, w.Body.String())
		}
	}
	if user, err := s.store.GetUserByID(ctx, "alice"); err != nil || user.Avatar != "0123456789abcdef" {
		t.Fatalf("the avatar was not saved: %q %v", user.Avatar, err)
	}
}
