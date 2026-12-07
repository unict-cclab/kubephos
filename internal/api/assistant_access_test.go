package api

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"kubephos.dev/kubephos/internal/storage"
)

// Administrators choose who chats with Angelo: everyone, or only the users they pick.
// Anyone else cannot see its status or chat with it.
func TestOnlyTheUsersChosenChatWithAngelo(t *testing.T) {
	s, pool := transferServer(t, "")
	if _, err := pool.Exec(context.Background(), `INSERT INTO users(id,username,role) VALUES('alice','alice','user'),('bob','bob','user'),('root','root','admin')`); err != nil {
		t.Fatal(err)
	}
	for _, handler := range []http.HandlerFunc{s.assistantAccess, s.saveAssistantAccess} {
		if w := assistantCall(handler, "user", `{}`); w.Code != 403 {
			t.Fatalf("a user managed the access: %d", w.Code)
		}
	}
	access := func(handler http.HandlerFunc, body string) storage.AssistantAccess {
		t.Helper()
		w := assistantCall(handler, "admin", body)
		var value storage.AssistantAccess
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &value) != nil {
			t.Fatalf("access: %d %s", w.Code, w.Body.String())
		}
		return value
	}
	status := func(user string) int { return assistantCall(s.assistantStatus, user, ``).Code }

	if value := access(s.assistantAccess, ``); !reflect.DeepEqual(value, storage.AssistantAccess{Everyone: true, UserIDs: []string{}}) || status("alice") != 200 || status("bob") != 200 {
		t.Fatalf("before any choice: %+v", value)
	}
	if value := access(s.saveAssistantAccess, `{"everyone":false,"userIds":["alice"]}`); !reflect.DeepEqual(value, storage.AssistantAccess{UserIDs: []string{"alice"}}) {
		t.Fatalf("chosen: %+v", value)
	}
	if status("alice") != 200 || status("bob") != 403 || status("admin") != 200 {
		t.Fatalf("status: alice %d, bob %d, admin %d", status("alice"), status("bob"), status("admin"))
	}
	if w := assistantCall(s.assistantChat, "bob", `{"messages":[{"role":"user","content":"Hi"}]}`); w.Code != 403 {
		t.Fatalf("bob chatted: %d", w.Code)
	}
	for _, invalid := range []string{`{"userIds":["root"]}`, `{"userIds":["ghost"]}`, `{"userIds":["alice","alice"]}`} {
		if w := assistantCall(s.saveAssistantAccess, "admin", invalid); w.Code != 422 {
			t.Fatalf("%s: %d", invalid, w.Code)
		}
	}
	// Back to everyone, the choice is forgotten.
	if value := access(s.saveAssistantAccess, `{"everyone":true,"userIds":["alice"]}`); !reflect.DeepEqual(value, storage.AssistantAccess{Everyone: true, UserIDs: []string{}}) || status("bob") != 200 {
		t.Fatalf("everyone again: %+v", value)
	}
}
