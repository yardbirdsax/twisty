package hostedauth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func mintSession(t *testing.T, h *Handler, s Session) *http.Cookie {
	t.Helper()
	v, err := h.keys.sealSession(s)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: SessionCookie, Value: v}
}

func TestAccountIDIsStableOpaqueAndKeyed(t *testing.T) {
	f := newFakeIdP(t)
	h := newTestHandler(t, f, nil)
	id := h.AccountID(Session{Sub: "sub-123"})
	if id == "" || id != h.AccountID(Session{Sub: "sub-123", Email: "other@example.com", EXP: 1}) {
		t.Fatalf("account id not stable across sessions: %q", id)
	}
	if id == h.AccountID(Session{Sub: "sub-456"}) {
		t.Fatal("different subjects share an account id")
	}
	if strings.Contains(id, "sub-123") {
		t.Fatalf("account id leaks the subject: %q", id)
	}
	sameKey := newTestHandler(t, f, nil)
	if id != sameKey.AccountID(Session{Sub: "sub-123"}) {
		t.Fatal("account id changed across handlers with the same key")
	}
	rotatedAccount := newTestHandler(t, f, func(c *Config) { c.AccountKey = bytes32(0x42) })
	if id == rotatedAccount.AccountID(Session{Sub: "sub-123"}) {
		t.Fatal("account id does not depend on the account key")
	}
	rotatedCookie := newTestHandler(t, f, func(c *Config) { c.CookieKey = bytes32(0x43) })
	if id != rotatedCookie.AccountID(Session{Sub: "sub-123"}) {
		t.Fatal("rotating the cookie key changed the account id")
	}
}

func TestAccountEndpoint(t *testing.T) {
	f := newFakeIdP(t)
	h := newTestHandler(t, f, nil)
	now := time.Now()
	live := Session{Sub: "sub-123", Email: "person@example.com", IAT: now.Unix(), EXP: now.Add(time.Hour).Unix()}

	get := func(c *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/api/session", nil)
		if c != nil {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		h.Account(rec, req)
		return rec
	}

	if rec := get(nil); rec.Code != http.StatusUnauthorized || rec.Body.Len() != 0 {
		t.Fatalf("signed out: %d %q", rec.Code, rec.Body.String())
	}
	expired := live
	expired.EXP = now.Add(-time.Minute).Unix()
	if rec := get(mintSession(t, h, expired)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expired session: %d", rec.Code)
	}

	rec := get(mintSession(t, h, live))
	if rec.Code != http.StatusOK {
		t.Fatalf("live session: %d", rec.Code)
	}
	var body struct {
		AccountID string `json:"account_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.AccountID != h.AccountID(live) {
		t.Fatalf("account id %q, want %q", body.AccountID, h.AccountID(live))
	}
	for _, leak := range []string{live.Sub, live.Email} {
		if strings.Contains(rec.Body.String(), leak) {
			t.Fatalf("response leaks %q: %s", leak, rec.Body.String())
		}
	}
}
