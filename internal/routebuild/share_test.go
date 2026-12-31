package routebuild

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yardbirdsax/twisty/internal/hostedauth"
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
		store:   routestore.New(memObjects{}),
		links:   &routelink.Links{Table: &memTable{}, Now: time.Now},
		limiter: newRateLimiter(shareRateMax, shareRateWindow),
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

func TestShareRateLimitIsPerUser(t *testing.T) {
	e := newE2EEnv(t)
	e.srv.sharer = newTestSharer()
	e.srv.sharer.limiter = newRateLimiter(2, time.Hour)
	e.srv.publicURL = "https://twisty.example"
	alice := e.newBrowser()
	alice.mustSignIn()
	body := `{"points":[[40.1,-75.2]]}`

	for i := 0; i < 2; i++ {
		shareURL(t, alice, body)
	}
	rec := alice.post("/api/share", body)
	if rec.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("third share: %d, want 429", rec.StatusCode)
	}
	if rec.Header.Get("Retry-After") == "" {
		t.Error("429 without Retry-After")
	}

	bob := e.newBrowser()
	if r := bob.signIn(map[string]any{"sub": "other-sub", "email": "op@example.com"}); !bob.has("__Host-twisty_session") {
		t.Fatalf("second sign-in failed: %d", r.StatusCode)
	}
	shareURL(t, bob, body)
}

func TestShareRejectsOversizedPayloads(t *testing.T) {
	e := newE2EEnv(t)
	e.srv.sharer = newTestSharer()
	e.srv.publicURL = "https://twisty.example"
	b := e.newBrowser()
	b.mustSignIn()

	// Body larger than the request read limit.
	huge := `{"points":[` + strings.Repeat("[1,2],", maxShareBodyBytes/6+1) + `[1,2]]}`
	if rec := b.post("/api/share", huge); rec.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("huge body: %d, want 413", rec.StatusCode)
	}

	// Within the read limit but over the compressed cap: pseudo-random points
	// do not compress well.
	var sb strings.Builder
	sb.WriteString(`{"points":[`)
	for i := 0; i < 400000; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		fmt.Fprintf(&sb, "[%.6f,%.6f]", float64(i*7919%180000)/1000-90, float64(i*104729%360000)/1000-180)
	}
	sb.WriteString(`]}`)
	if rec := b.post("/api/share", sb.String()); rec.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("incompressible route: %d, want 413", rec.StatusCode)
	}
}
func getRoute(t *testing.T, b *browser, path string) [][]float64 {
	t.Helper()
	rec := b.api(path)
	if rec.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %d %q", path, rec.StatusCode, rec.body)
	}
	var got routeResponse
	if err := json.Unmarshal([]byte(rec.body), &got); err != nil {
		t.Fatal(err)
	}
	return got.Points
}

func TestSecondUserOpensSharedLink(t *testing.T) {
	e := newE2EEnv(t)
	e.srv.sharer = newTestSharer()
	e.srv.publicURL = "https://twisty.example"
	alice := e.newBrowser()
	alice.mustSignIn()
	link := shareURL(t, alice, `{"points":[[40.1,-75.2],[40.2,-75.3]]}`)
	path := strings.TrimPrefix(link, "https://twisty.example")

	bob := e.newBrowser()
	if rec := bob.signIn(map[string]any{"sub": "other-sub", "email": "op@example.com"}); !bob.has("__Host-twisty_session") {
		t.Fatalf("second sign-in failed: %d", rec.StatusCode)
	}
	got := getRoute(t, bob, strings.Replace(path, "/r/", "/api/route/", 1))
	if len(got) != 2 || got[0][0] != 40.1 || got[1][1] != -75.3 {
		t.Errorf("route = %v, want the shared points", got)
	}
	if page := bob.get(path); page.StatusCode != http.StatusOK || !strings.Contains(page.body, "/static/build.js") {
		t.Errorf("GET %s: %d, want the editor page", path, page.StatusCode)
	}
}

func TestSharedLinkResponseExposesOnlyPoints(t *testing.T) {
	e := newE2EEnv(t)
	e.srv.sharer = newTestSharer()
	e.srv.publicURL = "https://twisty.example"
	b := e.newBrowser()
	b.mustSignIn()
	link := shareURL(t, b, `{"points":[[40.1,-75.2]]}`)

	rec := b.api(strings.Replace(strings.TrimPrefix(link, "https://twisty.example"), "/r/", "/api/route/", 1))
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(rec.body), &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 1 || fields["points"] == nil {
		t.Errorf("response fields = %v, want only points", fields)
	}
}

func TestUnknownLink(t *testing.T) {
	e := newE2EEnv(t)
	e.srv.sharer = newTestSharer()
	b := e.newBrowser()
	b.mustSignIn()
	unknown := "/r/" + strings.Repeat("A", 22)

	if rec := b.get(unknown); rec.StatusCode != http.StatusNotFound || !strings.Contains(rec.body, "doesn't exist") {
		t.Errorf("page: %d %q, want 404 not-found page", rec.StatusCode, rec.body)
	}
	if rec := b.api("/api/route/" + strings.Repeat("A", 22)); rec.StatusCode != http.StatusNotFound {
		t.Errorf("api: %d, want 404", rec.StatusCode)
	}
	if rec := b.api("/api/route/short"); rec.StatusCode != http.StatusNotFound {
		t.Errorf("malformed id: %d, want 404", rec.StatusCode)
	}
}

func TestSignedOutLinkRedirectsBackAfterLogin(t *testing.T) {
	e := newE2EEnv(t)
	e.srv.sharer = newTestSharer()
	b := e.newBrowser()
	link := "/r/" + strings.Repeat("A", 22)

	if rec := b.get(link); rec.StatusCode != http.StatusFound || rec.location() != "/login" {
		t.Fatalf("signed out: %d %q, want redirect to /login", rec.StatusCode, rec.location())
	}
	code, state := b.beginLogin(nil)
	if rec := b.callback(code, state); rec.location() != link {
		t.Errorf("after login redirected to %q, want %q", rec.location(), link)
	}
	if b.has("__Host-twisty_return") {
		t.Error("return cookie not cleared after login")
	}
}

func TestRejectedLoginDoesNotReachLink(t *testing.T) {
	e := newE2EEnv(t)
	e.srv.sharer = newTestSharer()
	b := e.newBrowser()
	b.get("/r/" + strings.Repeat("A", 22))

	code, state := b.beginLogin(map[string]any{"email": "stranger@example.com"})
	rec := b.callback(code, state)
	if b.has(hostedauth.SessionCookie) || rec.location() != "/login?error=1" {
		t.Errorf("rejected login: %q, want /login?error=1 and no session", rec.location())
	}
}

func TestSharedGPXMatchesExport(t *testing.T) {
	e := newE2EEnv(t)
	e.srv.sharer = newTestSharer()
	e.srv.publicURL = "https://twisty.example"
	alice := e.newBrowser()
	alice.mustSignIn()
	link := shareURL(t, alice, `{"points":[[40.1,-75.2],[40.2,-75.3],[40.3,-75.4]],"legs":[{"points":[[40.1,-75.2],[40.15,-75.25],[40.2,-75.3]]},{"points":[[40.2,-75.3],[40.25,-75.35],[40.3,-75.4]]}]}`)
	path := strings.TrimPrefix(link, "https://twisty.example") + "/gpx"

	want := alice.post("/api/export", `{"format":"gpx","waypoints":[{"lat":40.1,"lon":-75.2},{"lat":40.2,"lon":-75.3},{"lat":40.3,"lon":-75.4}],"legs":[{"points":[[40.1,-75.2],[40.15,-75.25],[40.2,-75.3]]},{"points":[[40.2,-75.3],[40.25,-75.35],[40.3,-75.4]]}]}`)
	if want.StatusCode != http.StatusOK {
		t.Fatalf("export: %d %q", want.StatusCode, want.body)
	}

	signedOut := e.newBrowser()
	got := signedOut.get(path)
	if got.StatusCode != http.StatusOK {
		t.Fatalf("GET %s signed out: %d %q", path, got.StatusCode, got.body)
	}
	if got.body != want.body {
		t.Errorf("shared GPX differs from export:\n%s\nwant:\n%s", got.body, want.body)
	}
	if h := got.Header.Get("Content-Disposition"); h != want.Header.Get("Content-Disposition") {
		t.Errorf("Content-Disposition = %q, want %q", h, want.Header.Get("Content-Disposition"))
	}
}

func TestSharedGPXWithoutLegsIsNotFound(t *testing.T) {
	e := newE2EEnv(t)
	e.srv.sharer = newTestSharer()
	e.srv.publicURL = "https://twisty.example"
	alice := e.newBrowser()
	alice.mustSignIn()
	link := shareURL(t, alice, `{"points":[[40.1,-75.2],[40.2,-75.3]]}`)
	rec := e.newBrowser().get(strings.TrimPrefix(link, "https://twisty.example") + "/gpx")
	if rec.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.StatusCode)
	}
}

func TestSharedGPXUnknownLink(t *testing.T) {
	e := newE2EEnv(t)
	e.srv.sharer = newTestSharer()
	rec := e.newBrowser().get("/r/" + strings.Repeat("A", 22) + "/gpx")
	if rec.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.StatusCode)
	}
}
