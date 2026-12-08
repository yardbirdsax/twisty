package hostedauth

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// guardFixture is a mux with one route per rule, behind a Guard.
func guardFixture(t *testing.T) (*Handler, http.Handler, func(role string) *http.Cookie) {
	t.Helper()
	f := newFakeIdP(t)
	h := newTestHandler(t, f, nil)
	mux := http.NewServeMux()
	ok := func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) }
	h.Register(mux)
	mux.HandleFunc("GET "+LoginPath, LoginPage)
	mux.HandleFunc("/", ok)
	mux.HandleFunc("/api/data", ok)
	mux.HandleFunc("POST /api/save", ok)
	mux.HandleFunc("/api/admin", ok)
	mux.HandleFunc("/api/health", ok)
	policy := Policy{
		"/": RuleSession, "/api/data": RuleSession, "POST /api/save": RuleSession,
		"/api/admin": RuleOperator, "/api/health": RulePrivate,
	}.Merge(AuthRoutes)
	role := func(s Session) string { return s.Email } // tests pass the role as the email
	g := h.Guard(mux, policy, role)
	mint := func(r string) *http.Cookie {
		now := time.Now()
		v, err := h.keys.sealSession(Session{Sub: "u", Email: r, IAT: now.Unix(), EXP: now.Add(time.Hour).Unix()})
		if err != nil {
			t.Fatal(err)
		}
		return &http.Cookie{Name: SessionCookie, Value: v}
	}
	return h, g, mint
}

func do(g http.Handler, method, path string, hdr map[string]string, c *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	if c != nil {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	g.ServeHTTP(rec, req)
	return rec
}

func TestGuardSignedOut(t *testing.T) {
	_, g, _ := guardFixture(t)

	rec := do(g, "GET", "/", map[string]string{"Accept": "text/html"}, nil)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/login" {
		t.Fatalf("html: got %d %q, want 302 /login", rec.Code, rec.Header().Get("Location"))
	}
	for _, p := range []string{"/api/data", "/api/admin"} {
		rec := do(g, "GET", p, map[string]string{"Accept": "text/html"}, nil)
		if rec.Code != http.StatusUnauthorized || rec.Body.Len() != 0 {
			t.Errorf("%s: got %d body %q, want bare 401", p, rec.Code, rec.Body.String())
		}
	}
	if rec := do(g, "GET", "/api/data", nil, nil); rec.Code != 401 || rec.Body.Len() != 0 {
		t.Errorf("api: got %d %q", rec.Code, rec.Body.String())
	}
	if rec := do(g, "GET", "/nonexistent", map[string]string{"Accept": "text/html"}, nil); rec.Code != http.StatusFound {
		t.Errorf("unknown path: got %d, want redirect to login", rec.Code)
	}
}

func TestGuardPublicSurface(t *testing.T) {
	_, g, _ := guardFixture(t)
	rec := do(g, "GET", "/login", nil, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "/auth/login") {
		t.Fatalf("login page: %d", rec.Code)
	}
	if body := rec.Body.String(); strings.Contains(body, "<script") || strings.Contains(strings.ToLower(body), "leaflet") {
		t.Error("sign-in page must carry no scripts or map code")
	}
	if rec := do(g, "GET", "/login?error=1", nil, nil); !strings.Contains(rec.Body.String(), "Sign-in failed") {
		t.Error("error banner missing")
	}
	// /auth/login and /auth/callback are reachable signed out (the handler
	// itself decides; they must not be redirected to /login).
	for _, p := range []string{"/auth/login", "/auth/callback"} {
		if rec := do(g, "GET", p, nil, nil); rec.Header().Get("Location") == "/login" || rec.Code == 401 {
			t.Errorf("%s was guarded", p)
		}
	}
}

func TestGuardSessionAndOperator(t *testing.T) {
	_, g, mint := guardFixture(t)
	if rec := do(g, "GET", "/api/data", nil, mint("user")); rec.Code != 200 {
		t.Errorf("user on session route: %d", rec.Code)
	}
	if rec := do(g, "GET", "/api/admin", nil, mint("user")); rec.Code != 403 {
		t.Errorf("user on operator route: %d, want 403", rec.Code)
	}
	if rec := do(g, "GET", "/api/admin", nil, mint("operator")); rec.Code != 200 {
		t.Errorf("operator on operator route: %d", rec.Code)
	}
}

func TestGuardPrivateAndUnruledRoutesDenied(t *testing.T) {
	h, _, mint := guardFixture(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) })
	mux.HandleFunc("/api/new", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) })
	g := h.Guard(mux, Policy{"/api/health": RulePrivate}, nil) // /api/new has no rule
	for _, p := range []string{"/api/health", "/api/new"} {
		if rec := do(g, "GET", p, nil, mint("operator")); rec.Code != 404 {
			t.Errorf("%s: %d, want 404 even with a session", p, rec.Code)
		}
	}
}

func TestGuardCSRF(t *testing.T) {
	_, g, mint := guardFixture(t)
	c := mint("user")
	origin := "https://twisty.example"
	cases := []struct {
		name string
		hdr  map[string]string
		want int
	}{
		{"cross-site origin", map[string]string{"Origin": "https://evil.example", CSRFHeader: "1"}, 403},
		{"cross-site fetch metadata", map[string]string{"Sec-Fetch-Site": "cross-site", CSRFHeader: "1"}, 403},
		{"no origin info", map[string]string{CSRFHeader: "1"}, 403},
		{"missing custom header", map[string]string{"Origin": origin}, 403},
		{"same origin with header", map[string]string{"Origin": origin, CSRFHeader: "1"}, 200},
		{"same-origin fetch metadata", map[string]string{"Sec-Fetch-Site": "same-origin", CSRFHeader: "1"}, 200},
	}
	for _, tc := range cases {
		if rec := do(g, "POST", "/api/save", tc.hdr, c); rec.Code != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, rec.Code, tc.want)
		}
	}
	// Rejected before auth: a signed-out cross-site POST is 403, not 401.
	if rec := do(g, "POST", "/api/save", map[string]string{"Origin": "https://evil.example"}, nil); rec.Code != 403 {
		t.Errorf("signed-out cross-site POST: %d", rec.Code)
	}
}

func TestGuardSecurityHeaders(t *testing.T) {
	_, g, mint := guardFixture(t)
	reqs := []*httptest.ResponseRecorder{
		do(g, "GET", "/", map[string]string{"Accept": "text/html"}, nil),  // redirect
		do(g, "GET", "/api/data", nil, nil),                               // 401
		do(g, "GET", "/api/data", nil, mint("user")),                      // 200
		do(g, "GET", "/api/health", nil, mint("user")),                    // 404
		do(g, "POST", "/api/save", map[string]string{"Origin": "x"}, nil), // 403
	}
	for i, rec := range reqs {
		hd := rec.Header()
		if hd.Get("Cache-Control") != "no-store" || hd.Get("X-Frame-Options") != "DENY" ||
			!strings.Contains(hd.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
			t.Errorf("response %d (%d) missing security headers: %v", i, rec.Code, hd)
		}
	}
	if csp := do(g, "GET", "/login", nil, nil).Header().Get("Content-Security-Policy"); strings.Contains(csp, "script-src") || strings.Contains(csp, "unpkg") {
		t.Errorf("login CSP too loose: %s", csp)
	}
}

func TestAuthRoutesMatchRegister(t *testing.T) {
	got := muxPatterns(t, "handler.go")
	want := []string{}
	for p, r := range AuthRoutes {
		if p != "GET "+LoginPath {
			want = append(want, p)
		}
		if r == RuleDeny {
			t.Errorf("%s has no rule", p)
		}
	}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("AuthRoutes %v does not match routes registered in Register %v", want, got)
	}
}

// muxPatterns returns the string-literal first argument of every
// mux.Handle/HandleFunc call in file.
func muxPatterns(t *testing.T, file string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || (sel.Sel.Name != "Handle" && sel.Sel.Name != "HandleFunc") {
			return true
		}
		if id, ok := sel.X.(*ast.Ident); !ok || id.Name != "mux" {
			return true
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if !ok {
			t.Errorf("%s: mux pattern must be a string literal so the coverage test can see it", file)
			return true
		}
		p, _ := strconv.Unquote(lit.Value)
		out = append(out, p)
		return true
	})
	return out
}
