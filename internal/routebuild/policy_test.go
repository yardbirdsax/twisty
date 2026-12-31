package routebuild

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/yardbirdsax/twisty/internal/hostedauth"
)

// muxPatterns returns the string-literal pattern of every mux.Handle or
// HandleFunc call in src (a file name or source text).
func muxPatterns(t *testing.T, name string, src any) map[string]bool {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), name, src, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || (sel.Sel.Name != "Handle" && sel.Sel.Name != "HandleFunc") {
			return true
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if !ok {
			t.Errorf("%s: mux pattern at %v must be a string literal", name, call.Pos())
			return true
		}
		p, _ := strconv.Unquote(lit.Value)
		out[p] = true
		return true
	})
	return out
}

// unruledRoutes returns the patterns in registered that hostedPolicy lacks.
func unruledRoutes(registered map[string]bool) []string {
	var missing []string
	for p := range registered {
		if hostedPolicy[p] == hostedauth.RuleDeny {
			missing = append(missing, p)
		}
	}
	sort.Strings(missing)
	return missing
}

// TestHostedPolicyCoversEveryRoute fails when a pattern is registered on a mux
// anywhere in this package (every non-test file, so server.go and policy.go
// alike) without an explicit rule in hostedPolicy, or when a rule names a
// route that no longer exists.
func TestHostedPolicyCoversEveryRoute(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	registered := map[string]bool{}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		for p := range muxPatterns(t, file, nil) {
			registered[p] = true
		}
	}
	if len(registered) == 0 {
		t.Fatal("found no mux registrations; the scan is broken")
	}
	if missing := unruledRoutes(registered); len(missing) > 0 {
		t.Errorf("routes with no rule in hostedPolicy: %v", missing)
	}
	for p := range hostedPolicy {
		// Auth routes are mounted by hostedauth.Handler.Register, not here.
		if _, auth := hostedauth.AuthRoutes[p]; !registered[p] && !auth {
			t.Errorf("hostedPolicy has a rule for unregistered route %q", p)
		}
	}
	for p, r := range hostedauth.AuthRoutes {
		if hostedPolicy[p] != r {
			t.Errorf("auth route %q lost its rule", p)
		}
	}
}

// TestCoverageScanSeesUnruledRoute proves the scan flags a route added in a
// hostedMux-style function (policy.go) with no policy entry.
func TestCoverageScanSeesUnruledRoute(t *testing.T) {
	src := `package routebuild
func (s *buildServer) hostedMux() {
	mux := s.newMux()
	mux.HandleFunc("/api/unruled", nil)
	mux.HandleFunc("GET /login", nil)
}`
	got := unruledRoutes(muxPatterns(t, "policy.go", src))
	if len(got) != 1 || got[0] != "/api/unruled" {
		t.Errorf("unruled = %v, want [/api/unruled]", got)
	}
}

// TestHostedPublicSurface pins the public surface to the sign-in routes and
// the static landing and docs pages, and shared GPX downloads.
func TestHostedPublicSurface(t *testing.T) {
	var got []string
	for p, r := range hostedPolicy {
		if r == hostedauth.RulePublic {
			got = append(got, p)
		}
	}
	sort.Strings(got)
	want := []string{"GET /auth/callback", "GET /auth/login", "GET /docs", "GET /docs/{$}", "GET /docs/{page}", "GET /login", "GET /r/{id}/gpx", "GET /{$}"}
	if len(got) != len(want) {
		t.Fatalf("public routes = %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("public routes = %v, want %v", got, want)
		}
	}
}

func testAuthHandler(t *testing.T) *hostedauth.Handler {
	t.Helper()
	h, err := hostedauth.New(hostedauth.Config{
		Provider:   hostedauth.Google("id", "secret"),
		PublicURL:  "https://twisty.example",
		CookieKey:  bytes.Repeat([]byte{1}, 32),
		AccountKey: bytes.Repeat([]byte{2}, 32),
	})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// registeredPattern returns the mux pattern a request resolves to.
func registeredPattern(mux *http.ServeMux, method, path string) string {
	_, p := mux.Handler(httptest.NewRequest(method, path, nil))
	return p
}

// TestHostedMuxMountsEveryAuthRoute fails when an AuthRoutes pattern is not
// registered on the mux the guard wraps. Without it the sign-in routes fall
// through to "/" and a signed-out visitor is redirected to /login forever.
func TestHostedMuxMountsEveryAuthRoute(t *testing.T) {
	s := &buildServer{}
	mux := s.hostedMux(testAuthHandler(t))
	for pattern := range hostedauth.AuthRoutes {
		method, path, _ := strings.Cut(pattern, " ")
		if got := registeredPattern(mux, method, path); got != pattern {
			t.Errorf("%s resolves to %q on the hosted mux, want it mounted", pattern, got)
		}
	}
	// The plain mux must not have them (local mode serves no auth routes).
	if got := registeredPattern(s.newMux(), "GET", "/login"); got == "GET /login" {
		t.Error("newMux must not mount the sign-in surface")
	}
}

// TestHostedSignedOutProbe drives the guarded hosted handler end to end.
func TestHostedSignedOutProbe(t *testing.T) {
	g := (&buildServer{}).hostedHandler(testAuthHandler(t), nil)
	html := map[string]string{"Accept": "text/html"}
	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		for k, v := range html {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		g.ServeHTTP(rec, req)
		return rec
	}
	if rec := get("/login"); rec.Code != http.StatusOK {
		t.Errorf("GET /login signed out: %d, want 200 (no redirect loop)", rec.Code)
	}
	if rec := get("/app"); rec.Code != http.StatusFound || rec.Header().Get("Location") != "/login" {
		t.Errorf("GET /app: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	// The landing page and docs are public: no redirect, cacheable.
	for _, path := range []string{"/", "/docs", "/docs/"} {
		rec := get(path)
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != publicCacheControl {
			t.Errorf("GET %s signed out: %d %q, want 200 with public cache headers", path, rec.Code, rec.Header().Get("Cache-Control"))
		}
	}
	if rec := get("/docs/getting-started"); rec.Code != http.StatusOK {
		t.Errorf("GET /docs/getting-started signed out: %d, want 200", rec.Code)
	}
	if rec := get("/docs/other"); rec.Code != http.StatusNotFound {
		t.Errorf("GET /docs/other: %d, want 404", rec.Code)
	}
	if rec := get("/auth/login"); rec.Code == http.StatusFound && rec.Header().Get("Location") == "/login" {
		t.Error("/auth/login fell through to the session route")
	}
}
