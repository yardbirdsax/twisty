package routebuild

// End-to-end auth suite for hosted mode (YOBR-46). It drives the real guarded
// handler, the real invite allowlist file and the real OIDC client against an
// httptest fake issuer, so it needs no network access to Google.
//
// Coverage of YOBR-36 section 6:
//
//	1 signed-out surface     TestE2ESignedOutSurface
//	2 happy path             TestE2EHappyPath
//	3 denied and rejected    TestE2ELoginRejections
//	4 expiry                 TestE2EExpiry
//	5 mid-session revocation TestE2ERevocationOnAllowlistRemoval, TestE2ERevocationOnEpochBump
//	6 logout and CSRF        TestE2ELogoutAndCSRF
//	7 local regression       TestE2ELocalModeUnchanged (plus the unchanged server_test.go suite)
//	8 fail-closed startup    TestE2EHostedStartupFailsClosed

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yardbirdsax/twisty/internal/hostedauth"
)

const (
	e2eClientID = "e2e-client"
	e2eOrigin   = "https://twisty.example"
	e2eSub      = "sub-alice"
	e2eEmail    = "alice@example.com"
)

// fakeIssuer is a minimal OIDC issuer: discovery, JWKS and a token endpoint
// that enforces single-use codes and PKCE.
type fakeIssuer struct {
	srv *httptest.Server
	key *rsa.PrivateKey

	mu        sync.Mutex
	codes     map[string]string // code -> nonce
	challenge map[string]string // code -> PKCE challenge
	claims    map[string]any    // overrides for the next token; nil value deletes
}

func newFakeIssuer(t *testing.T) *fakeIssuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeIssuer{key: key, codes: map[string]string{}, challenge: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{
			"issuer": f.srv.URL, "authorization_endpoint": f.srv.URL + "/authorize",
			"token_endpoint": f.srv.URL + "/token", "jwks_uri": f.srv.URL + "/jwks",
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "kid": "k1",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString([]byte{1, 0, 1}),
		}}})
	})
	mux.HandleFunc("/token", f.token)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeIssuer) token(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	f.mu.Lock()
	defer f.mu.Unlock()
	code := r.PostForm.Get("code")
	nonce, ok := f.codes[code]
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	pkceOK := base64.RawURLEncoding.EncodeToString(sum[:]) == f.challenge[code]
	if !ok || !pkceOK || r.PostForm.Get("client_secret") != "secret" {
		http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
		return
	}
	delete(f.codes, code) // single use, like a real issuer

	claims := map[string]any{
		"iss": f.srv.URL, "aud": e2eClientID, "sub": e2eSub, "email": e2eEmail,
		"email_verified": true, "nonce": nonce, "exp": time.Now().Add(time.Hour).Unix(),
	}
	for k, v := range f.claims {
		if v == nil {
			delete(claims, k)
		} else {
			claims[k] = v
		}
	}
	enc := func(v any) string { b, _ := json.Marshal(v); return base64.RawURLEncoding.EncodeToString(b) }
	signing := enc(map[string]string{"alg": "RS256", "kid": "k1"}) + "." + enc(claims)
	digest := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, digest[:])
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"id_token": signing + "." + base64.RawURLEncoding.EncodeToString(sig)})
}

// expect registers a code the issuer will honour for this login attempt.
func (f *fakeIssuer) expect(code, nonce, challenge string, claims map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.codes[code] = nonce
	f.challenge[code] = challenge
	f.claims = claims
}

// e2eEnv is a hosted server on a real listener: guard, allowlist file, OIDC
// client and a controllable clock.
type e2eEnv struct {
	t       *testing.T
	idp     *fakeIssuer
	auth    *hostedauth.Handler
	list    *hostedauth.Allowlist
	invites string
	srv     *buildServer
	ts      *httptest.Server
	clock   atomic.Int64 // unix nanos
}

const e2eInvites = "[[invite]]\nemail = \"" + e2eEmail + "\"\n\n[[invite]]\nemail = \"op@example.com\"\nrole = \"operator\"\n"

func newE2EEnv(t *testing.T) *e2eEnv {
	t.Helper()
	e := &e2eEnv{t: t, idp: newFakeIssuer(t)}
	e.clock.Store(time.Now().UnixNano())
	e.invites = filepath.Join(t.TempDir(), "invites.toml")
	e.writeInvites(e2eInvites)

	list, err := hostedauth.LoadAllowlist(e.invites, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.list = list
	e.auth, err = hostedauth.New(hostedauth.Config{
		Provider: hostedauth.Provider{
			Name: "fake", Issuer: e.idp.srv.URL, ClientID: e2eClientID, ClientSecret: "secret",
			Scopes: []string{"openid", "email"},
		},
		PublicURL:       e2eOrigin,
		SuccessRedirect: "/app",
		CookieKey:       make([]byte, 32),
		AccountKey:      []byte("0123456789abcdef0123456789abcdef"),
		Authorize:       list.Authorize,
		Revalidate:      list.Revalidate,
		Epoch:           list.Epoch,
		Now:             func() time.Time { return time.Unix(0, e.clock.Load()) },
	})
	if err != nil {
		t.Fatal(err)
	}
	e.srv = newStreamTestServer(t)
	e.srv.streamRecheck = 10 * time.Millisecond
	e.ts = httptest.NewServer(e.srv.hostedHandler(e.auth, list.Role))
	t.Cleanup(e.ts.Close)
	return e
}

func (e *e2eEnv) writeInvites(body string) {
	e.t.Helper()
	if err := os.WriteFile(e.invites, []byte(body), 0o600); err != nil {
		e.t.Fatal(err)
	}
}

func (e *e2eEnv) advance(d time.Duration) { e.clock.Add(int64(d)) }

// browser holds cookies by hand: the test server is plain HTTP, so a cookie
// jar would drop the Secure session cookie.
type browser struct {
	e       *e2eEnv
	cookies map[string]*http.Cookie
}

func (e *e2eEnv) newBrowser() *browser {
	return &browser{e: e, cookies: map[string]*http.Cookie{}}
}

type reply struct {
	*http.Response
	body string
}

func (b *browser) do(method, path string, hdr map[string]string, body string) reply {
	b.e.t.Helper()
	req, err := http.NewRequest(method, b.e.ts.URL+path, strings.NewReader(body))
	if err != nil {
		b.e.t.Fatal(err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	for _, c := range b.cookies {
		req.AddCookie(c)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		b.e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	for _, c := range resp.Cookies() {
		if c.MaxAge < 0 || c.Value == "" {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c
		}
	}
	return reply{resp, string(raw)}
}

func (b *browser) get(path string) reply {
	return b.do("GET", path, map[string]string{"Accept": "text/html"}, "")
}
func (b *browser) api(path string) reply { return b.do("GET", path, nil, "") }
func (b *browser) has(name string) bool  { _, ok := b.cookies[name]; return ok }
func (r reply) location() string         { return r.Header.Get("Location") }
func sameOrigin() map[string]string {
	return map[string]string{"Origin": e2eOrigin, hostedauth.CSRFHeader: "1"}
}
func (b *browser) post(path, body string) reply {
	return b.do("POST", path, sameOrigin(), body)
}

// beginLogin runs /auth/login and returns the state sent to the issuer, which
// the issuer is told to honour with the given claims.
func (b *browser) beginLogin(claims map[string]any) (code, state string) {
	b.e.t.Helper()
	rec := b.get("/auth/login")
	if rec.StatusCode != http.StatusFound {
		b.e.t.Fatalf("/auth/login: %d", rec.StatusCode)
	}
	loc, err := url.Parse(rec.location())
	if err != nil || !strings.HasPrefix(rec.location(), b.e.idp.srv.URL) {
		b.e.t.Fatalf("/auth/login redirected to %q, want the issuer", rec.location())
	}
	q := loc.Query()
	state = q.Get("state")
	code = "code-" + state[:8]
	b.e.idp.expect(code, q.Get("nonce"), q.Get("code_challenge"), claims)
	return code, state
}

func (b *browser) callback(code, state string) reply {
	return b.get("/auth/callback?" + url.Values{"code": {code}, "state": {state}}.Encode())
}

// signIn runs the whole flow and returns the callback response.
func (b *browser) signIn(claims map[string]any) reply {
	b.e.t.Helper()
	code, state := b.beginLogin(claims)
	return b.callback(code, state)
}

func (b *browser) mustSignIn() {
	b.e.t.Helper()
	if rec := b.signIn(nil); rec.location() != "/app" || !b.has(hostedauth.SessionCookie) {
		b.e.t.Fatalf("sign-in failed: %d %q", rec.StatusCode, rec.location())
	}
}

func e2ePolicyPath(pattern string) (method, path string) {
	method, path = "GET", pattern
	if m, p, ok := strings.Cut(pattern, " "); ok {
		method, path = m, p
	}
	return
}

// 1. A signed-out visitor reaches nothing but the sign-in surface.
func TestE2ESignedOutSurface(t *testing.T) {
	e := newE2EEnv(t)
	b := e.newBrowser()

	for pattern, rule := range hostedPolicy {
		method, path := e2ePolicyPath(pattern)
		// "/" is the catch-all; the landing page owns exactly "/" now.
		if rule == hostedauth.RulePublic || pattern == "/" {
			continue
		}
		var rec reply
		if method == "GET" && strings.HasPrefix(path, "/static/") {
			rec = b.api(path) // scripts are fetched without an HTML Accept header
		} else if method == "GET" {
			rec = b.get(path)
		} else {
			rec = b.do(method, path, sameOrigin(), "{}")
		}
		switch {
		case rule == hostedauth.RulePrivate:
			if rec.StatusCode != http.StatusNotFound {
				t.Errorf("%s: %d, want 404 (admin listener only)", pattern, rec.StatusCode)
			}
		case path == "/app" || strings.HasPrefix(path, "/r/"):
			if rec.StatusCode != http.StatusFound || rec.location() != "/login" {
				t.Errorf("%s: %d %q, want redirect to /login", pattern, rec.StatusCode, rec.location())
			}
		default:
			if rec.StatusCode != http.StatusUnauthorized {
				t.Errorf("%s: %d, want 401", pattern, rec.StatusCode)
			}
		}
		if strings.Contains(rec.body, "TWISTY_CONFIG") || strings.Contains(rec.body, "<script") {
			t.Errorf("%s leaked editor content to a signed-out visitor", pattern)
		}
		if method != "GET" || path != "/app" {
			if rec.StatusCode == http.StatusUnauthorized && rec.body != "" {
				t.Errorf("%s: 401 carries a body %q", pattern, rec.body)
			}
		}
	}

	// API reads are 401, not a redirect, even when the client accepts HTML.
	if rec := b.get("/api/score"); rec.StatusCode != http.StatusUnauthorized {
		t.Errorf("GET /api/score: %d, want 401", rec.StatusCode)
	}
	// Unknown paths fall to the session-guarded "/" and reveal nothing.
	if rec := b.get("/debug/pprof/"); rec.StatusCode != http.StatusFound || rec.location() != "/login" {
		t.Errorf("/debug/pprof/: %d %q, want redirect to /login", rec.StatusCode, rec.location())
	}

	login := b.get("/login")
	if login.StatusCode != http.StatusOK || strings.Contains(login.body, "TWISTY_CONFIG") || strings.Contains(login.body, "<script") {
		t.Errorf("/login: %d, want a script-free sign-in page", login.StatusCode)
	}
	if rec := b.get("/auth/callback"); rec.location() != "/login?error=1" {
		t.Errorf("bare /auth/callback: %d %q, want the generic failure redirect", rec.StatusCode, rec.location())
	}
}

// 2. An invited user signs in, loads the editor, calls the API and exports.
func TestE2EHappyPath(t *testing.T) {
	e := newE2EEnv(t)
	b := e.newBrowser()
	cb := b.signIn(nil)
	if cb.StatusCode != http.StatusFound || cb.location() != "/app" {
		t.Fatalf("callback: %d %q, want redirect to /app", cb.StatusCode, cb.location())
	}
	c := b.cookies[hostedauth.SessionCookie]
	if c == nil || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
		t.Fatalf("session cookie = %+v, want HttpOnly Secure SameSite=Lax Path=/", c)
	}
	if strings.Contains(c.Value, e2eEmail) || strings.Contains(c.Value, e2eSub) {
		t.Error("session cookie value exposes the identity")
	}

	page := b.get("/app")
	if page.StatusCode != http.StatusOK || !strings.Contains(page.body, "/static/config.js") {
		t.Fatalf("GET /app: %d, want the hosted editor", page.StatusCode)
	}
	if land := b.get("/"); land.StatusCode != http.StatusOK || strings.Contains(land.body, "/static/config.js") {
		t.Errorf("signed-in GET /: %d, want the public landing page", land.StatusCode)
	}
	if cfg := b.api("/static/config.js"); cfg.StatusCode != http.StatusOK || !strings.Contains(cfg.body, "hosted:true") {
		t.Fatalf("GET /static/config.js: %d %q, want hosted config", cfg.StatusCode, cfg.body)
	}
	if page.Header.Get("Referrer-Policy") != "strict-origin-when-cross-origin" {
		t.Errorf("Referrer-Policy = %q", page.Header.Get("Referrer-Policy"))
	}
	if csp := page.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self';") || strings.Contains(csp, "unpkg") {
		t.Errorf("CSP = %q, want script-src 'self' and no third-party host", csp)
	}
	if strings.Contains(page.body, "unpkg.com") || strings.Contains(page.body, "<script>") {
		t.Error("hosted page loads a third-party or inline script")
	}
	for h, want := range map[string]string{"Cache-Control": "no-store", "X-Frame-Options": "DENY"} {
		if page.Header.Get(h) != want {
			t.Errorf("%s = %q, want %q", h, page.Header.Get(h), want)
		}
	}
	if page.Header.Get("Content-Security-Policy") == "" {
		t.Error("editor page has no Content-Security-Policy")
	}

	sess := b.api("/api/session")
	var got struct {
		AccountID string `json:"account_id"`
	}
	if sess.StatusCode != http.StatusOK || json.Unmarshal([]byte(sess.body), &got) != nil || got.AccountID == "" {
		t.Fatalf("/api/session: %d %q", sess.StatusCode, sess.body)
	}
	if strings.Contains(sess.body, e2eSub) || strings.Contains(sess.body, e2eEmail) {
		t.Errorf("/api/session leaks the raw identity: %s", sess.body)
	}

	if rec := b.api("/api/tiles?bbox=0,0,0.1,0.1"); rec.StatusCode != http.StatusNoContent {
		t.Errorf("/api/tiles signed in: %d, want 204", rec.StatusCode)
	}

	exp := b.post("/api/export", `{"format":"gpx","waypoints":[{"lat":1,"lon":2}],"legs":[{"points":[[1,2],[1.1,2.1]]}]}`)
	if exp.StatusCode != http.StatusOK || exp.Header.Get("Content-Type") != "application/gpx+xml" || !strings.Contains(exp.body, "<gpx") {
		t.Fatalf("export: %d %q", exp.StatusCode, exp.Header.Get("Content-Type"))
	}

	// The operator-only route refuses an ordinary user.
	if rec := b.post("/api/refresh-viewport", "{}"); rec.StatusCode != http.StatusForbidden {
		t.Errorf("refresh-viewport as user: %d, want 403", rec.StatusCode)
	}
}

// 3. Denied and rejected logins end on the same generic page with no cookie.
func TestE2ELoginRejections(t *testing.T) {
	tests := []struct {
		name   string
		claims map[string]any
	}{
		{"unlisted email", map[string]any{"email": "mallory@example.com", "sub": "sub-mallory"}},
		{"unverified email", map[string]any{"email_verified": false}},
		{"wrong audience", map[string]any{"aud": "someone-else"}},
		{"wrong issuer", map[string]any{"iss": "https://evil.example"}},
		{"wrong nonce", map[string]any{"nonce": "not-the-nonce"}},
		{"expired ID token", map[string]any{"exp": time.Now().Add(-time.Hour).Unix()}},
		{"missing subject", map[string]any{"sub": nil}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newE2EEnv(t)
			b := e.newBrowser()
			rec := b.signIn(tc.claims)
			if rec.location() != "/login?error=1" || b.has(hostedauth.SessionCookie) {
				t.Fatalf("got %d %q, session cookie %v; want the generic failure and no session", rec.StatusCode, rec.location(), b.has(hostedauth.SessionCookie))
			}
			if rec := b.api("/api/session"); rec.StatusCode != http.StatusUnauthorized {
				t.Errorf("/api/session after rejection: %d, want 401", rec.StatusCode)
			}
		})
	}

	t.Run("wrong state", func(t *testing.T) {
		e := newE2EEnv(t)
		b := e.newBrowser()
		code, _ := b.beginLogin(nil)
		if rec := b.callback(code, "forged-state"); rec.location() != "/login?error=1" || b.has(hostedauth.SessionCookie) {
			t.Fatalf("forged state accepted: %d %q", rec.StatusCode, rec.location())
		}
	})

	t.Run("missing login cookie", func(t *testing.T) {
		e := newE2EEnv(t)
		b := e.newBrowser()
		code, state := b.beginLogin(nil)
		for name := range b.cookies {
			delete(b.cookies, name)
		}
		if rec := b.callback(code, state); rec.location() != "/login?error=1" {
			t.Fatalf("callback without the login cookie: %d %q", rec.StatusCode, rec.location())
		}
	})

	t.Run("replayed callback", func(t *testing.T) {
		e := newE2EEnv(t)
		b := e.newBrowser()
		code, state := b.beginLogin(nil)
		flow := maps.Clone(b.cookies)
		if rec := b.callback(code, state); rec.location() != "/app" {
			t.Fatalf("first callback: %d %q", rec.StatusCode, rec.location())
		}
		replay := e.newBrowser()
		replay.cookies = flow
		if rec := replay.callback(code, state); rec.location() != "/login?error=1" || replay.has(hostedauth.SessionCookie) {
			t.Fatalf("replayed callback: %d %q, want rejection", rec.StatusCode, rec.location())
		}
	})
}

// openStream connects to the segment stream and returns a channel that closes
// when the server ends it.
func (b *browser) openStream() <-chan struct{} {
	b.e.t.Helper()
	req, _ := http.NewRequest("GET", b.e.ts.URL+"/api/segments/stream", nil)
	for _, c := range b.cookies {
		req.AddCookie(c)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		b.e.t.Fatalf("open stream: %v %v", err, resp)
	}
	done := make(chan struct{})
	go func() {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		close(done)
	}()
	b.e.t.Cleanup(func() { resp.Body.Close() })
	return done
}

func requireClosed(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("stream stayed open after %s", what)
	}
}

func requireOpen(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
		t.Fatal("stream closed while the session was still valid")
	case <-time.After(100 * time.Millisecond):
	}
}

// 4. Past the session lifetime the API answers 401 and the stream closes.
func TestE2EExpiry(t *testing.T) {
	e := newE2EEnv(t)
	b := e.newBrowser()
	b.mustSignIn()
	done := b.openStream()
	requireOpen(t, done)

	e.advance(hostedauth.DefaultSessionLifetime + time.Minute)
	requireClosed(t, done, "the session expired")
	if rec := b.api("/api/session"); rec.StatusCode != http.StatusUnauthorized {
		t.Errorf("/api/session after expiry: %d, want 401", rec.StatusCode)
	}
	if rec := b.get("/app"); rec.StatusCode != http.StatusFound || rec.location() != "/login" {
		t.Errorf("GET /app after expiry: %d %q, want redirect to /login", rec.StatusCode, rec.location())
	}
}

// 5. Removing the invite ends access on the next request and closes the stream.
func TestE2ERevocationOnAllowlistRemoval(t *testing.T) {
	e := newE2EEnv(t)
	b := e.newBrowser()
	b.mustSignIn()
	if rec := b.api("/api/session"); rec.StatusCode != http.StatusOK {
		t.Fatalf("before revocation: %d", rec.StatusCode)
	}
	done := b.openStream()
	requireOpen(t, done)

	e.writeInvites("[[invite]]\nemail = \"op@example.com\"\nrole = \"operator\"\n")
	if err := e.list.Reload(); err != nil {
		t.Fatal(err)
	}
	if rec := b.api("/api/session"); rec.StatusCode != http.StatusUnauthorized {
		t.Errorf("/api/session after removal: %d, want 401", rec.StatusCode)
	}
	requireClosed(t, done, "the invite was removed")
	if rec := b.signIn(nil); rec.location() != "/login?error=1" {
		t.Errorf("sign-in after removal: %q, want the generic failure", rec.location())
	}
}

// 5b. Bumping the epoch signs everyone out at once.
func TestE2ERevocationOnEpochBump(t *testing.T) {
	e := newE2EEnv(t)
	b := e.newBrowser()
	b.mustSignIn()
	done := b.openStream()
	requireOpen(t, done)

	e.writeInvites("epoch = 2\n" + e2eInvites)
	if err := e.list.Reload(); err != nil {
		t.Fatal(err)
	}
	if rec := b.api("/api/session"); rec.StatusCode != http.StatusUnauthorized {
		t.Errorf("/api/session after epoch bump: %d, want 401", rec.StatusCode)
	}
	requireClosed(t, done, "the epoch was bumped")
	b.mustSignIn() // a fresh login works under the new epoch
}

// 6. Logout clears the cookie; cross-site and header-less POSTs are rejected.
func TestE2ELogoutAndCSRF(t *testing.T) {
	e := newE2EEnv(t)
	b := e.newBrowser()
	b.mustSignIn()

	cross := map[string]string{"Origin": "https://evil.example", hostedauth.CSRFHeader: "1"}
	if rec := b.do("POST", "/auth/logout", cross, ""); rec.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site logout: %d, want 403", rec.StatusCode)
	}
	if rec := b.do("POST", "/api/export", cross, `{"format":"gpx"}`); rec.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site export: %d, want 403", rec.StatusCode)
	}
	noHeader := map[string]string{"Origin": e2eOrigin}
	if rec := b.do("POST", "/auth/logout", noHeader, ""); rec.StatusCode != http.StatusForbidden {
		t.Errorf("logout without CSRF header: %d, want 403", rec.StatusCode)
	}
	if rec := b.do("POST", "/api/export", noHeader, `{"format":"gpx"}`); rec.StatusCode != http.StatusForbidden {
		t.Errorf("export without CSRF header: %d, want 403", rec.StatusCode)
	}
	if rec := b.api("/api/session"); rec.StatusCode != http.StatusOK {
		t.Fatalf("rejected POSTs ended the session: %d", rec.StatusCode)
	}

	out := b.post("/auth/logout", "")
	if out.StatusCode != http.StatusNoContent || b.has(hostedauth.SessionCookie) {
		t.Fatalf("logout: %d, cookie still held: %v", out.StatusCode, b.has(hostedauth.SessionCookie))
	}
	if rec := b.api("/api/session"); rec.StatusCode != http.StatusUnauthorized {
		t.Errorf("/api/session after logout: %d, want 401", rec.StatusCode)
	}
}

// 7. Plain `twisty build` serves without auth and mounts no sign-in surface.
func TestE2ELocalModeUnchanged(t *testing.T) {
	srv := newStreamTestServer(t)
	ts := httptest.NewServer(srv.newMux())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "hosted:false") {
		t.Errorf("local GET /: %d, want the editor with hosted:false", resp.StatusCode)
	}
	for _, path := range []string{"/login", "/auth/login", "/auth/callback", "/api/session"} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("local %s: %d, want it unmounted", path, resp.StatusCode)
		}
	}
	if resp, err := http.Get(ts.URL + "/api/health"); err != nil || resp.StatusCode != http.StatusOK {
		t.Errorf("local /api/health: %v %v, want 200 without auth", err, resp)
	}
}

// 8. Hosted mode refuses to start with missing config or no invites.
func TestE2EHostedStartupFailsClosed(t *testing.T) {
	if _, err := newHostedRuntime(Params{Hosted: true}); err == nil {
		t.Error("hosted with no config started")
	}

	p := validHosted(t)
	if err := os.WriteFile(p.InvitesPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newHostedRuntime(p); err == nil {
		t.Error("hosted with an empty allowlist started")
	}

	p = validHosted(t)
	p.InvitesPath = filepath.Join(t.TempDir(), "missing.toml")
	if _, err := newHostedRuntime(p); err == nil {
		t.Error("hosted with a missing allowlist file started")
	}
}
