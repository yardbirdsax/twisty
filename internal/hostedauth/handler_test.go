package hostedauth

import (
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const testClientID = "client-123"

var testKey = bytes32(7)

func bytes32(b byte) []byte {
	k := make([]byte, 32)
	for i := range k {
		k[i] = b
	}
	return k
}

// fakeIdP is a minimal OIDC issuer. Each test sets claims overrides before the
// callback; codes are single use like a real IdP.
type fakeIdP struct {
	srv   *httptest.Server
	key   *rsa.PrivateKey
	other *rsa.PrivateKey // for bad-signature tokens

	mu       sync.Mutex
	codes    map[string]string // code -> nonce
	chal     map[string]string // code -> PKCE challenge
	rawAlg   string            // if set, issue an unsigned/HMAC token with this alg
	override map[string]any
	badSig   bool
	lastForm url.Values
}

func newFakeIdP(t *testing.T) *fakeIdP {
	t.Helper()
	f := &fakeIdP{codes: map[string]string{}, chal: map[string]string{}}
	f.key, _ = rsa.GenerateKey(rand.Reader, 2048)
	f.other, _ = rsa.GenerateKey(rand.Reader, 2048)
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
			"n": base64.RawURLEncoding.EncodeToString(f.key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString([]byte{1, 0, 1}),
		}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		f.mu.Lock()
		defer f.mu.Unlock()
		f.lastForm = r.PostForm
		nonce, ok := f.codes[r.PostForm.Get("code")]
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		pkceOK := r.PostForm.Get("code_verifier") != "" && base64.RawURLEncoding.EncodeToString(sum[:]) == f.chal[r.PostForm.Get("code")]
		if !ok || r.PostForm.Get("client_secret") != "secret" || !pkceOK {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		delete(f.codes, r.PostForm.Get("code"))
		claims := map[string]any{
			"iss": f.srv.URL, "aud": testClientID, "sub": "sub-1", "email": "a@example.com",
			"email_verified": true, "nonce": nonce, "exp": time.Now().Add(time.Hour).Unix(),
		}
		for k, v := range f.override {
			if v == nil {
				delete(claims, k)
			} else {
				claims[k] = v
			}
		}
		if f.rawAlg != "" {
			json.NewEncoder(w).Encode(map[string]any{"id_token": signRaw(f.rawAlg, claims, f.key.N.Bytes())})
			return
		}
		key := f.key
		if f.badSig {
			key = f.other
		}
		json.NewEncoder(w).Encode(map[string]any{
			"access_token": "at", "refresh_token": "rt", "id_token": signJWT(t, key, claims),
		})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// signRaw builds a token with an arbitrary alg header: no signature for
// "none", an HMAC-SHA256 keyed with hmacKey (the public modulus, as in a
// key-confusion attack) otherwise.
func signRaw(alg string, claims map[string]any, hmacKey []byte) string {
	enc := func(v any) string { b, _ := json.Marshal(v); return base64.RawURLEncoding.EncodeToString(b) }
	signing := enc(map[string]string{"alg": alg, "kid": "k1"}) + "." + enc(claims)
	if alg == "none" {
		return signing + "."
	}
	m := hmac.New(sha256.New, hmacKey)
	m.Write([]byte(signing))
	return signing + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func signJWT(t *testing.T, key *rsa.PrivateKey, claims map[string]any) string {
	t.Helper()
	enc := func(v any) string { b, _ := json.Marshal(v); return base64.RawURLEncoding.EncodeToString(b) }
	signing := enc(map[string]string{"alg": "RS256", "kid": "k1"}) + "." + enc(claims)
	d := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, d[:])
	if err != nil {
		t.Fatal(err)
	}
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func newTestHandler(t *testing.T, f *fakeIdP, mut func(*Config)) *Handler {
	t.Helper()
	cfg := Config{
		Provider:  Provider{Name: "fake", Issuer: f.srv.URL, ClientID: testClientID, ClientSecret: "secret", Scopes: []string{"openid", "email"}},
		PublicURL: "https://twisty.example", CookieKey: testKey, AccountKey: bytes32(0x11),
	}
	if mut != nil {
		mut(&cfg)
	}
	h, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// startLogin runs /auth/login, registers a code at the IdP bound to the nonce,
// and returns what the browser would hold.
func startLogin(t *testing.T, h *Handler, f *fakeIdP) (code string, state string, flow *http.Cookie) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.Login(rec, httptest.NewRequest("GET", "/auth/login", nil))
	if rec.Code != http.StatusFound {
		t.Fatalf("login status %d", rec.Code)
	}
	loc, _ := url.Parse(rec.Header().Get("Location"))
	q := loc.Query()
	if q.Get("redirect_uri") != "https://twisty.example/auth/callback" || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		t.Fatalf("bad auth URL: %v", q)
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == flowCookie {
			flow = c
		}
	}
	if flow == nil {
		t.Fatal("no flow cookie")
	}
	code = "code-" + q.Get("state")[:8]
	f.mu.Lock()
	f.chal[code] = q.Get("code_challenge")
	f.codes[code] = q.Get("nonce")
	f.mu.Unlock()
	return code, q.Get("state"), flow
}

func callback(h *Handler, code, state string, flow *http.Cookie) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/auth/callback?"+url.Values{"code": {code}, "state": {state}}.Encode(), nil)
	if flow != nil {
		req.AddCookie(flow)
	}
	h.Callback(rec, req)
	return rec
}

func sessionCookie(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == SessionCookie && c.MaxAge >= 0 && c.Value != "" {
			return c
		}
	}
	return nil
}

func TestLoginSuccess(t *testing.T) {
	f := newFakeIdP(t)
	h := newTestHandler(t, f, nil)
	code, state, flow := startLogin(t, h, f)
	rec := callback(h, code, state, flow)
	if loc := rec.Header().Get("Location"); loc != "/" {
		t.Fatalf("redirect %q", loc)
	}
	c := sessionCookie(rec)
	if c == nil {
		t.Fatal("no session cookie")
	}
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Domain != "" {
		t.Fatalf("bad cookie attrs: %+v", c)
	}
	if f.lastForm.Get("code_verifier") == "" || f.lastForm.Get("redirect_uri") != "https://twisty.example/auth/callback" {
		t.Fatalf("token request missing PKCE/redirect: %v", f.lastForm)
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(c)
	s, err := h.Validate(req)
	if err != nil || s.Sub != "sub-1" {
		t.Fatalf("validate: %v %+v", err, s)
	}
	// Cookie must hold only the four fields and no email or tokens.
	if strings.Contains(c.Value, "example.com") {
		t.Fatal("cookie leaks email in plaintext")
	}
}

func TestLoginRejections(t *testing.T) {
	soon := time.Now().Add(time.Hour).Unix()
	past := time.Now().Add(-time.Hour).Unix()
	cases := []struct {
		name     string
		override map[string]any
		badSig   bool
	}{
		{"wrong nonce", map[string]any{"nonce": "other"}, false},
		{"missing nonce", map[string]any{"nonce": nil}, false},
		{"wrong aud", map[string]any{"aud": "someone-else"}, false},
		{"multiple aud", map[string]any{"aud": []string{testClientID, "x"}}, false},
		{"wrong iss", map[string]any{"iss": "https://evil.example"}, false},
		{"expired", map[string]any{"exp": past}, false},
		{"unverified email", map[string]any{"email_verified": false}, false},
		{"missing email_verified", map[string]any{"email_verified": nil}, false},
		{"missing sub", map[string]any{"sub": nil}, false},
		{"bad signature", map[string]any{"exp": soon}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeIdP(t)
			f.override, f.badSig = tc.override, tc.badSig
			h := newTestHandler(t, f, nil)
			code, state, flow := startLogin(t, h, f)
			rec := callback(h, code, state, flow)
			if sessionCookie(rec) != nil {
				t.Fatal("session issued")
			}
			if loc := rec.Header().Get("Location"); loc != "/login?error=1" {
				t.Fatalf("redirect %q", loc)
			}
		})
	}
}

func TestRejectsNonRS256Algorithms(t *testing.T) {
	for _, alg := range []string{"none", "HS256"} {
		t.Run(alg, func(t *testing.T) {
			f := newFakeIdP(t)
			f.rawAlg = alg
			h := newTestHandler(t, f, nil)
			code, state, flow := startLogin(t, h, f)
			if sessionCookie(callback(h, code, state, flow)) != nil {
				t.Fatalf("session issued for alg %s", alg)
			}
		})
	}
}

func TestPKCEVerifierMustMatchChallenge(t *testing.T) {
	f := newFakeIdP(t)
	h := newTestHandler(t, f, nil)
	code, state, flow := startLogin(t, h, f)
	f.mu.Lock()
	f.chal[code] = "not-the-challenge"
	f.mu.Unlock()
	if sessionCookie(callback(h, code, state, flow)) != nil {
		t.Fatal("session issued although verifier does not match challenge")
	}
}

func TestWrongState(t *testing.T) {
	f := newFakeIdP(t)
	h := newTestHandler(t, f, nil)
	code, _, flow := startLogin(t, h, f)
	rec := callback(h, code, "forged", flow)
	if sessionCookie(rec) != nil {
		t.Fatal("session issued")
	}
}

func TestMissingOrTamperedFlowCookie(t *testing.T) {
	f := newFakeIdP(t)
	h := newTestHandler(t, f, nil)
	code, state, flow := startLogin(t, h, f)
	if sessionCookie(callback(h, code, state, nil)) != nil {
		t.Fatal("session issued without flow cookie")
	}
	tampered := *flow
	tampered.Value = "A" + flow.Value[1:]
	if sessionCookie(callback(h, code, state, &tampered)) != nil {
		t.Fatal("session issued with tampered flow cookie")
	}
}

func TestFlowCookieExpires(t *testing.T) {
	f := newFakeIdP(t)
	now := time.Now()
	h := newTestHandler(t, f, func(c *Config) { c.Now = func() time.Time { return now } })
	code, state, flow := startLogin(t, h, f)
	now = now.Add(flowTTL + time.Second)
	if sessionCookie(callback(h, code, state, flow)) != nil {
		t.Fatal("session issued after login attempt expired")
	}
}

func TestReplay(t *testing.T) {
	f := newFakeIdP(t)
	h := newTestHandler(t, f, nil)
	code, state, flow := startLogin(t, h, f)
	first := callback(h, code, state, flow)
	if sessionCookie(first) == nil {
		t.Fatal("first login failed")
	}
	// The flow cookie is cleared on the first callback.
	var cleared bool
	for _, c := range first.Result().Cookies() {
		if c.Name == flowCookie && c.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Fatal("flow cookie not cleared")
	}
	// Replay with no cookie, and with a stolen cookie: the IdP rejects the used code.
	if sessionCookie(callback(h, code, state, nil)) != nil {
		t.Fatal("replay without cookie succeeded")
	}
	if sessionCookie(callback(h, code, state, flow)) != nil {
		t.Fatal("replay with stolen flow cookie succeeded")
	}
}

func TestAuthorizeHook(t *testing.T) {
	f := newFakeIdP(t)
	h := newTestHandler(t, f, func(c *Config) {
		c.Authorize = func(id Identity) error { return errors.New("not invited") }
	})
	code, state, flow := startLogin(t, h, f)
	if sessionCookie(callback(h, code, state, flow)) != nil {
		t.Fatal("session issued to unauthorized identity")
	}
}

func TestSessionLifetimeShort(t *testing.T) {
	f := newFakeIdP(t)
	now := time.Now()
	h := newTestHandler(t, f, func(c *Config) {
		c.SessionLifetime = 30 * time.Second
		c.Now = func() time.Time { return now }
	})
	code, state, flow := startLogin(t, h, f)
	c := sessionCookie(callback(h, code, state, flow))
	if c.MaxAge != 30 {
		t.Fatalf("MaxAge %d", c.MaxAge)
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(c)
	now = now.Add(29 * time.Second)
	if _, err := h.Validate(req); err != nil {
		t.Fatalf("should be valid: %v", err)
	}
	now = now.Add(2 * time.Second)
	if _, err := h.Validate(req); err == nil {
		t.Fatal("should be expired (no sliding renewal)")
	}
}

func TestDefaultLifetime(t *testing.T) {
	f := newFakeIdP(t)
	h := newTestHandler(t, f, nil)
	if h.lifetime != 12*time.Hour {
		t.Fatalf("lifetime %v", h.lifetime)
	}
}

func TestEpochRevokes(t *testing.T) {
	f := newFakeIdP(t)
	epoch := int64(1)
	h := newTestHandler(t, f, func(c *Config) { c.Epoch = func() int64 { return epoch } })
	code, state, flow := startLogin(t, h, f)
	c := sessionCookie(callback(h, code, state, flow))
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(c)
	if _, err := h.Validate(req); err != nil {
		t.Fatal(err)
	}
	epoch = 2
	if _, err := h.Validate(req); err == nil {
		t.Fatal("epoch bump did not revoke")
	}
}

func TestSessionTamperAndWrongKey(t *testing.T) {
	f := newFakeIdP(t)
	h := newTestHandler(t, f, nil)
	code, state, flow := startLogin(t, h, f)
	c := sessionCookie(callback(h, code, state, flow))
	req := func(v string) *http.Request {
		r := httptest.NewRequest("GET", "/", nil)
		r.AddCookie(&http.Cookie{Name: SessionCookie, Value: v})
		return r
	}
	if _, err := h.Validate(req(c.Value[:len(c.Value)-2] + "AA")); err == nil {
		t.Fatal("tampered cookie accepted")
	}
	h2 := newTestHandler(t, f, func(c *Config) { c.CookieKey = bytes32(9) })
	if _, err := h2.Validate(req(c.Value)); err == nil {
		t.Fatal("cookie accepted under a different key")
	}
	if _, err := h.Validate(httptest.NewRequest("GET", "/", nil)); err == nil {
		t.Fatal("no cookie accepted")
	}
}

func TestLogout(t *testing.T) {
	f := newFakeIdP(t)
	h := newTestHandler(t, f, nil)
	do := func(mut func(*http.Request)) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/auth/logout", nil)
		mut(req)
		rec := httptest.NewRecorder()
		h.Logout(rec, req)
		return rec
	}
	if rec := do(func(r *http.Request) {}); rec.Code != http.StatusForbidden {
		t.Fatalf("no origin/header: %d", rec.Code)
	}
	if rec := do(func(r *http.Request) { r.Header.Set("Origin", "https://evil.example"); r.Header.Set(CSRFHeader, "1") }); rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin: %d", rec.Code)
	}
	if rec := do(func(r *http.Request) { r.Header.Set("Origin", "https://twisty.example") }); rec.Code != http.StatusForbidden {
		t.Fatalf("missing header: %d", rec.Code)
	}
	rec := do(func(r *http.Request) { r.Header.Set("Origin", "https://twisty.example"); r.Header.Set(CSRFHeader, "1") })
	if rec.Code != http.StatusNoContent {
		t.Fatalf("valid logout: %d", rec.Code)
	}
	var cleared bool
	for _, c := range rec.Result().Cookies() {
		cleared = cleared || (c.Name == SessionCookie && c.MaxAge < 0)
	}
	if !cleared {
		t.Fatal("session cookie not cleared")
	}
	if rec := do(func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-origin"); r.Header.Set(CSRFHeader, "1") }); rec.Code != http.StatusNoContent {
		t.Fatalf("sec-fetch-site: %d", rec.Code)
	}
}

func TestRedirectURIIgnoresHostHeader(t *testing.T) {
	f := newFakeIdP(t)
	h := newTestHandler(t, f, nil)
	req := httptest.NewRequest("GET", "/auth/login", nil)
	req.Host = "evil.example"
	rec := httptest.NewRecorder()
	h.Login(rec, req)
	if !strings.Contains(rec.Header().Get("Location"), url.QueryEscape("https://twisty.example/auth/callback")) {
		t.Fatalf("redirect uri not from public URL: %s", rec.Header().Get("Location"))
	}
}

func TestNewValidation(t *testing.T) {
	good := Config{Provider: Google("id", "secret"), PublicURL: "https://x.example", CookieKey: testKey, AccountKey: bytes32(0x11)}
	if _, err := New(good); err != nil {
		t.Fatal(err)
	}
	for _, ok := range []string{"https://x.example/", "http://localhost:8080", "http://127.0.0.1:8080"} {
		c := good
		c.PublicURL = ok
		if _, err := New(c); err != nil {
			t.Errorf("%s rejected: %v", ok, err)
		}
	}
	for name, mut := range map[string]func(*Config){
		"short key":         func(c *Config) { c.CookieKey = []byte("short") },
		"short account key": func(c *Config) { c.AccountKey = []byte("short") },
		"no account key":    func(c *Config) { c.AccountKey = nil },
		"no public":         func(c *Config) { c.PublicURL = "" },
		"relative url":      func(c *Config) { c.PublicURL = "/x" },
		"http remote":       func(c *Config) { c.PublicURL = "http://x.example" },
		"path":              func(c *Config) { c.PublicURL = "https://x.example/twisty" },
		"query":             func(c *Config) { c.PublicURL = "https://x.example/?a=b" },
		"ftp":               func(c *Config) { c.PublicURL = "ftp://x.example" },
		"no client id":      func(c *Config) { c.Provider.ClientID = "" },
		"no secret":         func(c *Config) { c.Provider.ClientSecret = "" },
		"no issuer":         func(c *Config) { c.Provider.Issuer = "" },
	} {
		c := good
		mut(&c)
		if _, err := New(c); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestCustomClaimMapping(t *testing.T) {
	f := newFakeIdP(t)
	f.override = map[string]any{"verified": true, "email_verified": nil, "uid": "u-9"}
	h := newTestHandler(t, f, func(c *Config) {
		c.Provider.MapClaims = func(cl map[string]any) (Identity, error) {
			v, _ := cl["verified"].(bool)
			u, _ := cl["uid"].(string)
			return Identity{Subject: u, EmailVerified: v}, nil
		}
	})
	code, state, flow := startLogin(t, h, f)
	c := sessionCookie(callback(h, code, state, flow))
	if c == nil {
		t.Fatal("login failed")
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(c)
	if s, _ := h.Validate(req); s.Sub != "u-9" {
		t.Fatalf("sub %q", s.Sub)
	}
}
