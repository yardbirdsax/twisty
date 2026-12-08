package hostedauth

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func testLogger() (*slog.Logger, *syncBuf) {
	buf := &syncBuf{}
	return slog.New(slog.NewTextHandler(buf, nil)), buf
}

func writeInvites(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newAllowlist(t *testing.T, body string) (*Allowlist, string, *syncBuf) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "invites.toml")
	writeInvites(t, path, body)
	log, buf := testLogger()
	a, err := LoadAllowlist(path, log)
	if err != nil {
		t.Fatal(err)
	}
	return a, path, buf
}

const baseInvites = `
epoch = 1
[[invite]]
email = "a@example.com"
[[invite]]
email = "Pinned@example.com"
sub = "sub-pinned"
role = "operator"
`

func TestAuthorizeMatching(t *testing.T) {
	a, _, _ := newAllowlist(t, baseInvites)
	cases := []struct {
		name string
		id   Identity
		ok   bool
	}{
		{"unpinned verified", Identity{Subject: "x", Email: "a@example.com", EmailVerified: true}, true},
		{"unpinned email case-insensitive", Identity{Subject: "x", Email: "A@Example.com", EmailVerified: true}, true},
		{"unpinned unverified", Identity{Subject: "x", Email: "a@example.com"}, false},
		{"unknown email", Identity{Subject: "x", Email: "z@example.com", EmailVerified: true}, false},
		{"pinned right sub", Identity{Subject: "sub-pinned", Email: "pinned@example.com", EmailVerified: true}, true},
		{"pinned different sub same email", Identity{Subject: "other", Email: "pinned@example.com", EmailVerified: true}, false},
	}
	for _, c := range cases {
		err := a.Authorize(c.id)
		if (err == nil) != c.ok {
			t.Errorf("%s: err=%v, want ok=%v", c.name, err, c.ok)
		}
		if err != nil && !errors.Is(err, ErrNotInvited) {
			t.Errorf("%s: err %v is not ErrNotInvited", c.name, err)
		}
	}
}

func TestRoles(t *testing.T) {
	a, _, _ := newAllowlist(t, baseInvites)
	if r := a.Role(Session{Sub: "x", Email: "a@example.com"}); r != RoleUser {
		t.Fatalf("default role %q", r)
	}
	if r := a.Role(Session{Sub: "sub-pinned"}); r != RoleOperator {
		t.Fatalf("pinned role %q", r)
	}
	if r := a.Role(Session{Sub: "x", Email: "nobody@example.com"}); r != "" {
		t.Fatalf("uninvited role %q", r)
	}
}

func TestExpiry(t *testing.T) {
	a, _, _ := newAllowlist(t, `
[[invite]]
email = "a@example.com"
expires = 2027-01-31
`)
	now := time.Date(2027, 1, 31, 23, 59, 0, 0, time.UTC)
	a.now = func() time.Time { return now }
	s := Session{Sub: "x", Email: "a@example.com"}
	id := Identity{Subject: "x", Email: "a@example.com", EmailVerified: true}
	if err := a.Revalidate(s); err != nil {
		t.Fatalf("valid through end of expiry day: %v", err)
	}
	if err := a.Authorize(id); err != nil {
		t.Fatal(err)
	}
	now = time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
	if err := a.Revalidate(s); !errors.Is(err, ErrNotInvited) {
		t.Fatalf("expired session accepted: %v", err)
	}
	if err := a.Authorize(id); !errors.Is(err, ErrNotInvited) {
		t.Fatalf("expired invite allowed to sign in: %v", err)
	}
}

func TestRevalidatePinnedRejectsOtherSub(t *testing.T) {
	a, _, _ := newAllowlist(t, baseInvites)
	// A session from before the operator pinned the entry: unpinned then, now
	// pinned to a different sub, so the old session must stop working.
	if err := a.Revalidate(Session{Sub: "other", Email: "pinned@example.com"}); err == nil {
		t.Fatal("pinned entry accepted a different sub with the same email")
	}
}

func TestEpochFromFile(t *testing.T) {
	a, path, _ := newAllowlist(t, baseInvites)
	if a.Epoch() != 1 {
		t.Fatalf("epoch %d", a.Epoch())
	}
	writeInvites(t, path, strings.Replace(baseInvites, "epoch = 1", "epoch = 2", 1))
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	if a.Epoch() != 2 {
		t.Fatalf("epoch after reload %d", a.Epoch())
	}
	writeInvites(t, path, strings.Replace(baseInvites, "epoch = 1\n", "", 1))
	if err := a.Reload(); err != nil || a.Epoch() != 0 {
		t.Fatalf("missing epoch should be 0: %v %d", err, a.Epoch())
	}
}

func TestFirstLoginLogsSubForUnpinnedOnly(t *testing.T) {
	a, _, buf := newAllowlist(t, baseInvites)
	if err := a.Authorize(Identity{Subject: "sub-abc", Email: "a@example.com", EmailVerified: true}); err != nil {
		t.Fatal(err)
	}
	if out := buf.String(); !strings.Contains(out, "level=INFO") || !strings.Contains(out, "sub-abc") {
		t.Fatalf("expected INFO log with sub, got %q", out)
	}
	buf.mu.Lock()
	buf.b.Reset()
	buf.mu.Unlock()
	if err := a.Authorize(Identity{Subject: "sub-pinned", Email: "pinned@example.com", EmailVerified: true}); err != nil {
		t.Fatal(err)
	}
	if buf.String() != "" {
		t.Fatalf("pinned login should not log a pin hint: %q", buf.String())
	}
}

func TestLoadRejectsBadFiles(t *testing.T) {
	cases := map[string]string{
		"empty":           "",
		"syntax":          "[[invite\nemail=",
		"bad email":       "[[invite]]\nemail = \"nope\"\n",
		"bad role":        "[[invite]]\nemail = \"a@example.com\"\nrole = \"root\"\n",
		"duplicate email": "[[invite]]\nemail = \"a@example.com\"\n[[invite]]\nemail = \"A@example.com\"\n",
		"duplicate sub":   "[[invite]]\nemail = \"a@example.com\"\nsub = \"s\"\n[[invite]]\nemail = \"b@example.com\"\nsub = \"s\"\n",
		"unknown key":     "[[invite]]\nemail = \"a@example.com\"\nexpire = 2027-01-01\n",
		"bad expiry":      "[[invite]]\nemail = \"a@example.com\"\nexpires = \"soon\"\n",
	}
	for name, body := range cases {
		path := filepath.Join(t.TempDir(), "invites.toml")
		writeInvites(t, path, body)
		if _, err := LoadAllowlist(path, nil); err == nil {
			t.Errorf("%s: LoadAllowlist accepted bad file", name)
		}
	}
	if _, err := LoadAllowlist(filepath.Join(t.TempDir(), "missing.toml"), nil); err == nil {
		t.Error("missing file accepted")
	}
}

// The easy-to-miss rule: a bad reload must leave the previous list fully in
// force (entries, roles and epoch) and log an error.
func TestReloadFailureKeepsLastGoodList(t *testing.T) {
	bad := map[string]string{
		"syntax error":    "[[invite\n",
		"empty file":      "",
		"invalid entry":   "epoch = 99\n[[invite]]\nemail = \"x@example.com\"\nrole = \"root\"\n",
		"duplicate email": "epoch = 99\n[[invite]]\nemail = \"x@example.com\"\n[[invite]]\nemail = \"x@example.com\"\n",
	}
	for name, body := range bad {
		t.Run(name, func(t *testing.T) {
			a, path, buf := newAllowlist(t, baseInvites)
			writeInvites(t, path, body)
			if err := a.Reload(); err == nil {
				t.Fatal("Reload returned nil for a bad file")
			}
			if !strings.Contains(buf.String(), "level=ERROR") || !strings.Contains(buf.String(), "keeping last good list") {
				t.Fatalf("no error logged: %q", buf.String())
			}
			if err := a.Authorize(Identity{Subject: "x", Email: "a@example.com", EmailVerified: true}); err != nil {
				t.Fatalf("last good entry lost: %v", err)
			}
			if err := a.Revalidate(Session{Sub: "sub-pinned"}); err != nil {
				t.Fatalf("last good pinned entry lost: %v", err)
			}
			if a.Epoch() != 1 {
				t.Fatalf("epoch changed to %d by a failed reload", a.Epoch())
			}
			if err := a.Authorize(Identity{Subject: "x", Email: "x@example.com", EmailVerified: true}); err == nil {
				t.Fatal("entry from the bad file took effect")
			}
		})
	}
}

func TestReloadFailureThenRecovery(t *testing.T) {
	a, path, _ := newAllowlist(t, baseInvites)
	writeInvites(t, path, "[[invite\n")
	_ = a.Reload()
	writeInvites(t, path, "[[invite]]\nemail = \"new@example.com\"\n")
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	if err := a.Authorize(Identity{Subject: "x", Email: "new@example.com", EmailVerified: true}); err != nil {
		t.Fatalf("recovery did not apply: %v", err)
	}
	if err := a.Authorize(Identity{Subject: "x", Email: "a@example.com", EmailVerified: true}); err == nil {
		t.Fatal("removed entry still allowed after recovery")
	}
}

func TestReloadWhenFileMissingKeepsList(t *testing.T) {
	a, path, buf := newAllowlist(t, baseInvites)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := a.Reload(); err == nil {
		t.Fatal("expected error")
	}
	a.reloadIfChanged() // mid-rename in an editor or config sync
	if !strings.Contains(buf.String(), "level=ERROR") {
		t.Fatalf("no error logged: %q", buf.String())
	}
	if err := a.Revalidate(Session{Sub: "x", Email: "a@example.com"}); err != nil {
		t.Fatalf("list lost when file vanished: %v", err)
	}
}

func TestStatFailureLoggedOnceAndRecovers(t *testing.T) {
	a, path, buf := newAllowlist(t, baseInvites)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		a.reloadIfChanged()
	}
	if n := strings.Count(buf.String(), "stat failed"); n != 1 {
		t.Fatalf("stat failure logged %d times, want 1", n)
	}
	if err := a.Revalidate(Session{Sub: "x", Email: "a@example.com"}); err != nil {
		t.Fatalf("list lost while file missing: %v", err)
	}
	// File returns with new content; even with identical mtime and size the
	// recovery forces a reload.
	writeInvites(t, path, strings.Replace(baseInvites, "a@example.com", "c@example.com", 1))
	if err := os.Chtimes(path, a.lastMod, a.lastMod); err != nil {
		t.Fatal(err)
	}
	a.reloadIfChanged()
	if err := a.Revalidate(Session{Sub: "x", Email: "c@example.com"}); err != nil {
		t.Fatalf("file did not reload after reappearing: %v", err)
	}
	// A second outage is logged again.
	os.Remove(path)
	a.reloadIfChanged()
	if n := strings.Count(buf.String(), "stat failed"); n != 2 {
		t.Fatalf("second outage logged %d total, want 2", n)
	}
}

func TestWatchReloadsOnFileChange(t *testing.T) {
	a, path, _ := newAllowlist(t, baseInvites)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { a.Watch(ctx, 10*time.Millisecond); close(done) }()
	defer func() { cancel(); <-done }()

	writeInvites(t, path, "[[invite]]\nemail = \"b@example.com\"\n")
	future := time.Now().Add(time.Hour)
	_ = os.Chtimes(path, future, future)
	eventually(t, func() bool {
		return a.Authorize(Identity{Subject: "x", Email: "b@example.com", EmailVerified: true}) == nil
	})
}

func TestWatchBadFileLoggedOnceAndKeepsList(t *testing.T) {
	a, path, buf := newAllowlist(t, baseInvites)
	a.lastMod = time.Time{} // force first tick to see a change
	writeInvites(t, path, "[[invite\n")
	for range 5 {
		a.reloadIfChanged()
	}
	if n := strings.Count(buf.String(), "reload failed"); n != 1 {
		t.Fatalf("bad file logged %d times, want 1", n)
	}
	if err := a.Revalidate(Session{Sub: "x", Email: "a@example.com"}); err != nil {
		t.Fatalf("list lost: %v", err)
	}
}

func eventually(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met in time")
}

// --- end to end through the handler with a fake IdP ---

func allowlistHandler(t *testing.T, f *fakeIdP, a *Allowlist) *Handler {
	return newTestHandler(t, f, func(c *Config) {
		c.Authorize = a.Authorize
		c.Revalidate = a.Revalidate
		c.Epoch = a.Epoch
	})
}

func signIn(t *testing.T, h *Handler, f *fakeIdP) *httptest.ResponseRecorder {
	code, state, flow := startLogin(t, h, f)
	return callback(h, code, state, flow)
}

func TestHandlerRemovalExpiryAndEpochTakeEffectWithoutRestart(t *testing.T) {
	f := newFakeIdP(t)
	a, path, _ := newAllowlist(t, "epoch = 1\n[[invite]]\nemail = \"a@example.com\"\n[[invite]]\nemail = \"b@example.com\"\n")
	h := allowlistHandler(t, f, a)

	// fake IdP issues a@example.com by default.
	rec := signIn(t, h, f)
	c := sessionCookie(rec)
	if c == nil {
		t.Fatal("invited user could not sign in")
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(c)
	if _, err := h.Validate(req); err != nil {
		t.Fatal(err)
	}

	// Remove: rejected on the next request, and cannot sign in again.
	writeInvites(t, path, "epoch = 1\n[[invite]]\nemail = \"b@example.com\"\n")
	if err := a.Reload(); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Validate(req); err == nil {
		t.Fatal("removed user still validates")
	}
	if sessionCookie(signIn(t, h, f)) != nil {
		t.Fatal("removed user could sign in")
	}

	// Add back: same cookie works again (no restart, nothing stored server-side).
	writeInvites(t, path, "epoch = 1\n[[invite]]\nemail = \"a@example.com\"\n")
	_ = a.Reload()
	if _, err := h.Validate(req); err != nil {
		t.Fatalf("re-added user rejected: %v", err)
	}

	// Expire.
	a.now = func() time.Time { return time.Date(2030, 1, 2, 0, 0, 0, 0, time.UTC) }
	writeInvites(t, path, "epoch = 1\n[[invite]]\nemail = \"a@example.com\"\nexpires = 2030-01-01\n")
	_ = a.Reload()
	if _, err := h.Validate(req); err == nil {
		t.Fatal("expired user still validates")
	}

	// Epoch bump revokes every session even for a valid invite.
	writeInvites(t, path, "epoch = 1\n[[invite]]\nemail = \"a@example.com\"\n")
	_ = a.Reload()
	if _, err := h.Validate(req); err != nil {
		t.Fatal(err)
	}
	writeInvites(t, path, "epoch = 2\n[[invite]]\nemail = \"a@example.com\"\n")
	_ = a.Reload()
	if _, err := h.Validate(req); err == nil {
		t.Fatal("epoch bump did not revoke the session")
	}
}

func TestHandlerPinnedRejectsDifferentSubSameEmail(t *testing.T) {
	f := newFakeIdP(t)
	a, _, _ := newAllowlist(t, "[[invite]]\nemail = \"a@example.com\"\nsub = \"sub-1\"\n")
	h := allowlistHandler(t, f, a)
	if sessionCookie(signIn(t, h, f)) == nil { // fake IdP default sub is sub-1
		t.Fatal("pinned sub could not sign in")
	}
	f.override = map[string]any{"sub": "sub-attacker"}
	if sessionCookie(signIn(t, h, f)) != nil {
		t.Fatal("different sub with the same email signed in")
	}
}

func TestHandlerBadReloadKeepsSessionsWorking(t *testing.T) {
	f := newFakeIdP(t)
	a, path, _ := newAllowlist(t, "epoch = 5\n[[invite]]\nemail = \"a@example.com\"\n")
	h := allowlistHandler(t, f, a)
	c := sessionCookie(signIn(t, h, f))
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(c)

	writeInvites(t, path, "epoch = 6\n[[invite\n") // would revoke everyone if applied
	if err := a.Reload(); err == nil {
		t.Fatal("expected reload error")
	}
	if _, err := h.Validate(req); err != nil {
		t.Fatalf("a failed reload revoked a valid session: %v", err)
	}
}

func TestSessionStillHidesEmail(t *testing.T) {
	f := newFakeIdP(t)
	a, _, _ := newAllowlist(t, "[[invite]]\nemail = \"a@example.com\"\n")
	c := sessionCookie(signIn(t, allowlistHandler(t, f, a), f))
	if strings.Contains(c.Value, "example.com") {
		t.Fatal("cookie leaks email in plaintext")
	}
}
