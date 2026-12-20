package routebuild

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yardbirdsax/twisty/internal/routelink"
	"github.com/yardbirdsax/twisty/internal/routestore"
)

type memObjects map[string][]byte

func (m memObjects) PutIfAbsent(_ context.Context, key string, body []byte) error {
	if _, ok := m[key]; !ok {
		m[key] = body
	}
	return nil
}

func (m memObjects) Get(_ context.Context, key string) ([]byte, error) {
	b, ok := m[key]
	if !ok {
		return nil, routestore.ErrNotFound
	}
	return b, nil
}

type memTable []routelink.Record

func (t *memTable) GetByID(id string) (*routelink.Record, error) {
	for _, r := range *t {
		if r.ID == id {
			return &r, nil
		}
	}
	return nil, nil
}

func (t *memTable) GetByOwnerHash(owner, hash string) (*routelink.Record, error) {
	for _, r := range *t {
		if r.Owner == owner && r.ContentHash == hash {
			return &r, nil
		}
	}
	return nil, nil
}

func (t *memTable) Put(r routelink.Record) error {
	*t = append(*t, r)
	return nil
}

func newTestSharer() *sharer {
	return &sharer{
		store: routestore.New(memObjects{}),
		links: &routelink.Links{Table: &memTable{}, Now: time.Now},
	}
}

func shareURL(t *testing.T, b *browser, body string) string {
	t.Helper()
	rec := b.post("/api/share", body)
	if rec.StatusCode != http.StatusOK {
		t.Fatalf("share: %d %q", rec.StatusCode, rec.body)
	}
	var got shareResponse
	if err := json.Unmarshal([]byte(rec.body), &got); err != nil {
		t.Fatal(err)
	}
	return got.URL
}

func TestShareReturnsOpaqueLinkPerUser(t *testing.T) {
	e := newE2EEnv(t)
	e.srv.sharer = newTestSharer()
	e.srv.publicURL = "https://twisty.example"
	alice := e.newBrowser()
	alice.mustSignIn()
	route := `{"points":[[40.1,-75.2],[40.2,-75.3]]}`

	first := shareURL(t, alice, route)
	if !strings.HasPrefix(first, "https://twisty.example/r/") || len(strings.TrimPrefix(first, "https://twisty.example/r/")) != 22 {
		t.Fatalf("url = %q, want https://twisty.example/r/<22-char id>", first)
	}
	if again := shareURL(t, alice, route); again != first {
		t.Errorf("same user, same route: %q then %q, want the same link", first, again)
	}

	bob := e.newBrowser()
	if rec := bob.signIn(map[string]any{"sub": "other-sub", "email": "op@example.com"}); !bob.has("__Host-twisty_session") {
		t.Fatalf("second sign-in failed: %d", rec.StatusCode)
	}
	if other := shareURL(t, bob, route); other == first {
		t.Errorf("different user got the same link %q", other)
	}
}

func TestShareRejections(t *testing.T) {
	e := newE2EEnv(t)
	e.srv.sharer = newTestSharer()
	e.srv.publicURL = "https://twisty.example"

	if rec := e.newBrowser().post("/api/share", `{"points":[[1,2]]}`); rec.StatusCode != http.StatusUnauthorized {
		t.Errorf("signed out: %d, want 401", rec.StatusCode)
	}

	b := e.newBrowser()
	b.mustSignIn()
	for name, body := range map[string]string{
		"malformed JSON":   `{"points":`,
		"no points":        `{"points":[]}`,
		"latitude range":   `{"points":[[91,0]]}`,
		"longitude range":  `{"points":[[0,181]]}`,
		"wrong point size": `{"points":[[1,2,3]]}`,
		"short point":      `{"points":[[1]]}`,
	} {
		if rec := b.post("/api/share", body); rec.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", name, rec.StatusCode)
		}
	}
}

func TestShareUnconfigured(t *testing.T) {
	e := newE2EEnv(t)
	b := e.newBrowser()
	b.mustSignIn()
	if rec := b.post("/api/share", `{"points":[[1,2]]}`); rec.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("unconfigured: %d, want 503", rec.StatusCode)
	}
}
