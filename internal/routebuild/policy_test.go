package routebuild

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/yardbirdsax/twisty/internal/hostedauth"
)

// TestHostedPolicyCoversEveryRoute fails when a pattern is registered on the
// build mux without an explicit rule in hostedPolicy (default deny), or when a
// rule names a route that no longer exists.
func TestHostedPolicyCoversEveryRoute(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "server.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	registered := map[string]bool{}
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
			t.Errorf("mux pattern at %v must be a string literal", call.Pos())
			return true
		}
		p, _ := strconv.Unquote(lit.Value)
		registered[p] = true
		return true
	})
	if len(registered) == 0 {
		t.Fatal("found no mux registrations; the scan is broken")
	}
	var missing []string
	for p := range registered {
		if hostedPolicy[p] == hostedauth.RuleDeny {
			missing = append(missing, p)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("routes with no rule in hostedPolicy: %v", missing)
	}
	for p := range hostedPolicy {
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

// TestHostedPublicSurface pins the public surface to the sign-in routes.
func TestHostedPublicSurface(t *testing.T) {
	var got []string
	for p, r := range hostedPolicy {
		if r == hostedauth.RulePublic {
			got = append(got, p)
		}
	}
	sort.Strings(got)
	want := []string{"GET /auth/callback", "GET /auth/login", "GET /login"}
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
		Provider:  hostedauth.Google("id", "secret"),
		PublicURL: "https://twisty.example",
		CookieKey: bytes.Repeat([]byte{1}, 32),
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
	if rec := get("/"); rec.Code != http.StatusFound || rec.Header().Get("Location") != "/login" {
		t.Errorf("GET /: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if rec := get("/auth/login"); rec.Code == http.StatusFound && rec.Header().Get("Location") == "/login" {
		t.Error("/auth/login fell through to the session route")
	}
}
