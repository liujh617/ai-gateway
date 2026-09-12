package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestValidEndUserID(t *testing.T) {
	valid := []string{
		"a",
		"user-123",
		"alice@example.com",
		"tenant:user_01.v2",
		strings.Repeat("u", 128),
	}
	for _, raw := range valid {
		if !ValidEndUserID(raw) {
			t.Errorf("ValidEndUserID(%q) = false, want true", raw)
		}
	}

	invalid := []string{
		"",
		" leading-space",
		"trailing-space ",
		"inner space",
		"中文用户",
		"user;drop",
		strings.Repeat("u", 129),
	}
	for _, raw := range invalid {
		if ValidEndUserID(raw) {
			t.Errorf("ValidEndUserID(%q) = true, want false", raw)
		}
	}
}

func TestNormalizeEndUser(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"empty stays empty", "", ""},
		{"whitespace only stays empty", "   ", ""},
		{"trims surrounding space", " alice ", "alice"},
		{"replaces invalid chars", "alice cooper#1", "alice_cooper_1"},
		{"replaces non-ascii", "用户-01", "__-01"},
		{"keeps allowed chars", "tenant:user_01.v2@x", "tenant:user_01.v2@x"},
		{"truncates to 128 chars", strings.Repeat("a", 200), strings.Repeat("a", 128)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeEndUser(tc.raw); got != tc.want {
				t.Fatalf("NormalizeEndUser(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestUserContextMiddleware(t *testing.T) {
	var captured string
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured = UserFromContext(r.Context())
		w.WriteHeader(http.StatusNoContent)
	})
	handler := UserContext(testErrorWriter{})(next)

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set(EndUserIDHeader, "alice@example.com")
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("valid header status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if captured != "alice@example.com" {
		t.Fatalf("context user = %q", captured)
	}

	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("missing header status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if captured != "" {
		t.Fatalf("context user after missing header = %q, want empty", captured)
	}
}

func TestUserContextMiddlewareRejectsInvalidHeader(t *testing.T) {
	handler := UserContext(testErrorWriter{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("next handler must not run for invalid X-User-Id")
	}))

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set(EndUserIDHeader, "bad user id")
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if body := rr.Body.String(); !strings.Contains(body, "invalid X-User-Id header") || !strings.Contains(body, "invalid_request_error") {
		t.Fatalf("body = %s", body)
	}
}

func TestUserContextMiddlewareSkipsPublicPaths(t *testing.T) {
	called := false
	handler := UserContext(testErrorWriter{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		if UserFromContext(r.Context()) != "" {
			t.Fatal("public path request must not carry user context")
		}
		w.WriteHeader(http.StatusOK)
	}))

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Header.Set(EndUserIDHeader, "bad user id")
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK || !called {
		t.Fatalf("status = %d called = %t", rr.Code, called)
	}
}
