package api

import (
	"context"
	"kubephos.dev/kubephos/internal/domain"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAlertEndpointsRequireAdministrator(t *testing.T) {
	s := &Server{}
	for _, handler := range []http.HandlerFunc{s.listAlertRules, s.alertRuleOptions, s.saveAlertRule, s.deleteAlertRule, s.testAlertRule} {
		req := httptest.NewRequest("POST", "/", strings.NewReader(`{}`))
		req = req.WithContext(context.WithValue(req.Context(), authenticatedUserKey{}, domain.User{ID: "member", Role: "user"}))
		w := httptest.NewRecorder()
		handler(w, req)
		if w.Code != 403 {
			t.Fatalf("status=%d", w.Code)
		}
	}
}
