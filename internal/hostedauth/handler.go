package hostedauth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/yardbirdsax/twisty/internal/metrics"
)

// DefaultSessionLifetime is the absolute session lifetime when none is set.
const DefaultSessionLifetime = 12 * time.Hour

// CSRFHeader must be present, with any value, on POST /auth/logout.
const CSRFHeader = "X-Twisty-CSRF"

// Config configures a Handler.
type Config struct {
	Provider Provider
	// PublicURL is the externally visible base URL (https). The redirect URI
	// is derived from it; the Host header is never used.
	PublicURL string
	// CookieKey is the 32-byte secret for session and login cookies.
	CookieKey []byte
	// AccountKey is the 32-byte HMAC key for opaque account ids. It is separate
	// from CookieKey, so rotating either leaves the other's output unchanged.
	AccountKey []byte
	// SessionLifetime is the absolute session lifetime. Zero means
	// DefaultSessionLifetime. There is no sliding renewal.
	SessionLifetime time.Duration
	// Authorize decides whether a verified identity may sign in (the invite
	// allowlist, YOBR-41). Nil allows everyone the IdP verified.
	Authorize func(Identity) error
	// Revalidate is called by Validate for every otherwise-valid session, so
	// access can end mid-session (allowlist removal or expiry, YOBR-41). Nil
	// accepts every session.
	Revalidate func(Session) error
	// Epoch returns the current revocation epoch stamped into new sessions and
	// compared by Validate. Nil means a constant 0.
	Epoch func() int64
	// TileImgSrc is the CSP img-src source for map tiles. Empty means
	// DefaultTileImgSrc.
	TileImgSrc string
	// HTTPClient is used for discovery, JWKS and the token exchange.
	HTTPClient *http.Client
	// SuccessRedirect is where a completed login goes. Default "/".
	SuccessRedirect string
	// FailureRedirect is where a failed login goes. Default "/login?error=1".
	FailureRedirect string
	Logger          *slog.Logger
	// Now is for tests.
	Now func() time.Time
}

// Handler serves /auth/login, /auth/callback and /auth/logout.
type Handler struct {
	cfg         Config
	keys        *keys
	issuer      *issuerClient
	redirectURI string
	origin      string
	lifetime    time.Duration
	now         func() time.Time
	log         *slog.Logger
	editorCSP   string
}

// New validates cfg and returns a Handler. It performs no network I/O.
func New(cfg Config) (*Handler, error) {
	if err := cfg.Provider.validate(); err != nil {
		return nil, err
	}
	u, err := url.Parse(cfg.PublicURL)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("public URL %q must be an absolute URL", cfg.PublicURL)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if h := u.Hostname(); h != "localhost" && h != "127.0.0.1" && h != "::1" {
			return nil, fmt.Errorf("public URL %q must use https (http is allowed only for localhost)", cfg.PublicURL)
		}
	default:
		return nil, fmt.Errorf("public URL %q must use https", cfg.PublicURL)
	}
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return nil, fmt.Errorf("public URL %q must be an origin only (no path, query, fragment or userinfo)", cfg.PublicURL)
	}
	if len(cfg.AccountKey) != 32 {
		return nil, fmt.Errorf("account key must be 32 bytes, got %d", len(cfg.AccountKey))
	}
	k, err := deriveKeys(cfg.CookieKey)
	if err != nil {
		return nil, err
	}
	h := &Handler{cfg: cfg, keys: k, lifetime: cfg.SessionLifetime, now: cfg.Now, log: cfg.Logger}
	tileSrc := cfg.TileImgSrc
	if tileSrc == "" {
		tileSrc = DefaultTileImgSrc
	}
	h.editorCSP = buildEditorCSP(tileSrc)
	h.origin = u.Scheme + "://" + u.Host
	h.redirectURI = h.origin + "/auth/callback"
	if h.lifetime <= 0 {
		h.lifetime = DefaultSessionLifetime
	}
	if h.now == nil {
		h.now = time.Now
	}
	if h.log == nil {
		h.log = slog.Default()
	}
	if h.cfg.SuccessRedirect == "" {
		h.cfg.SuccessRedirect = "/"
	}
	if h.cfg.FailureRedirect == "" {
		h.cfg.FailureRedirect = "/login?error=1"
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second, Transport: metrics.Transport("oidc")}
	}
	h.issuer = &issuerClient{issuer: cfg.Provider.Issuer, http: hc}
	return h, nil
}

// Register mounts the auth routes on mux.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/login", h.Login)
	mux.HandleFunc("GET /auth/callback", h.Callback)
	mux.HandleFunc("POST /auth/logout", h.Logout)
}

func (h *Handler) epoch() int64 {
	if h.cfg.Epoch != nil {
		return h.cfg.Epoch()
	}
	return 0
}

// Validate returns the session carried by r if it is intact, unexpired and
// from the current epoch. Callers (the route guard) decide what to do on error.
func (h *Handler) Validate(r *http.Request) (Session, error) {
	c, err := r.Cookie(SessionCookie)
	if err != nil {
		return Session{}, errors.New("no session")
	}
	s, err := h.keys.openSession(c.Value, h.now())
	if err != nil {
		return Session{}, err
	}
	if s.Epoch != h.epoch() {
		return Session{}, errors.New("session revoked")
	}
	if h.cfg.Revalidate != nil {
		if err := h.cfg.Revalidate(s); err != nil {
			return Session{}, fmt.Errorf("session revoked: %w", err)
		}
	}
	return s, nil
}

// AccountID returns the session's opaque account id, HMAC(key, iss|sub). It is
// stable for an account across sessions and never reveals the raw subject.
func (h *Handler) AccountID(s Session) string {
	return accountID(h.cfg.AccountKey, h.cfg.Provider.Issuer, s.Sub)
}

// Account answers GET /api/session with the signed-in account's opaque id. A
// session that is missing, expired, revoked or no longer allowed gets a bare
// 401, so the editor can end its session.
func (h *Handler) Account(w http.ResponseWriter, r *http.Request) {
	s, err := h.Validate(r)
	if err != nil {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		AccountID string `json:"account_id"`
	}{h.AccountID(s)})
}

// Login starts the authorization code flow with PKCE.
func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	d, err := h.issuer.discovery(r.Context())
	if err != nil {
		h.log.Error("auth: discovery failed", "err", err)
		http.Error(w, "sign-in unavailable", http.StatusBadGateway)
		return
	}
	state, err1 := randomString()
	nonce, err2 := randomString()
	verifier, err3 := randomString()
	if err := errors.Join(err1, err2, err3); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	cookie, err := h.keys.signFlow(flowState{State: state, Nonce: nonce, Verifier: verifier, EXP: h.now().Add(flowTTL).Unix()})
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	h.setCookie(w, flowCookie, cookie, flowTTL)

	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {h.cfg.Provider.ClientID},
		"redirect_uri":          {h.redirectURI},
		"scope":                 {strings.Join(h.cfg.Provider.Scopes, " ")},
		"state":                 {state},
		"nonce":                 {nonce},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
	}
	http.Redirect(w, r, d.AuthorizationEndpoint+"?"+q.Encode(), http.StatusFound)
}

// Callback completes the flow and sets the session cookie.
func (h *Handler) Callback(w http.ResponseWriter, r *http.Request) {
	// The login cookie is single use: clear it whatever happens.
	h.clearCookie(w, flowCookie)

	if err := h.complete(w, r); err != nil {
		h.log.Warn("auth: login rejected", "err", err)
		http.Redirect(w, r, h.cfg.FailureRedirect, http.StatusFound)
		return
	}
	dest := h.cfg.SuccessRedirect
	if c, err := r.Cookie(returnCookie); err == nil && sharedLinkPath.MatchString(c.Value) {
		dest = c.Value
	}
	h.clearCookie(w, returnCookie)
	http.Redirect(w, r, dest, http.StatusFound)
}

func (h *Handler) complete(w http.ResponseWriter, r *http.Request) error {
	c, err := r.Cookie(flowCookie)
	if err != nil {
		return errors.New("missing login cookie")
	}
	flow, err := h.keys.openFlow(c.Value, h.now())
	if err != nil {
		return err
	}
	q := r.URL.Query()
	if got := q.Get("state"); got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(flow.State)) != 1 {
		return errors.New("state mismatch")
	}
	if e := q.Get("error"); e != "" {
		return fmt.Errorf("provider returned error %q", e)
	}
	code := q.Get("code")
	if code == "" {
		return errors.New("missing code")
	}
	idToken, err := h.exchange(r.Context(), code, flow.Verifier)
	if err != nil {
		return err
	}
	claims, err := h.issuer.verifyIDToken(r.Context(), idToken, h.cfg.Provider.ClientID, flow.Nonce, h.now())
	if err != nil {
		return err
	}
	id, err := h.cfg.Provider.mapClaims(claims)
	if err != nil {
		return err
	}
	if !id.EmailVerified {
		return errors.New("email not verified")
	}
	if h.cfg.Authorize != nil {
		if err := h.cfg.Authorize(id); err != nil {
			return fmt.Errorf("not authorized: %w", err)
		}
	}
	now := h.now()
	value, err := h.keys.sealSession(Session{Sub: id.Subject, Email: id.Email, IAT: now.Unix(), EXP: now.Add(h.lifetime).Unix(), Epoch: h.epoch()})
	if err != nil {
		return err
	}
	h.setCookie(w, SessionCookie, value, h.lifetime)
	return nil
}

// exchange trades the code for tokens and returns only the ID token; the
// access token and any refresh token are discarded unread.
func (h *Handler) exchange(ctx context.Context, code, verifier string) (string, error) {
	d, err := h.issuer.discovery(ctx)
	if err != nil {
		return "", err
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {h.redirectURI},
		"client_id":     {h.cfg.Provider.ClientID},
		"client_secret": {h.cfg.Provider.ClientSecret},
		"code_verifier": {verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := h.issuer.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("token exchange: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token exchange: status %d", resp.StatusCode)
	}
	var tr struct {
		IDToken string `json:"id_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&tr); err != nil || tr.IDToken == "" {
		return "", errors.New("token exchange: no id_token in response")
	}
	return tr.IDToken, nil
}

// Logout clears the session cookie. It is CSRF-checked: the request must be
// same-origin and carry CSRFHeader.
func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	if !h.SameOrigin(r) || r.Header.Get(CSRFHeader) == "" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	h.clearCookie(w, SessionCookie)
	w.WriteHeader(http.StatusNoContent)
}

// SameOrigin reports whether r came from the configured public origin, using
// Origin, falling back to Sec-Fetch-Site. A request with neither is rejected.
func (h *Handler) SameOrigin(r *http.Request) bool {
	if o := r.Header.Get("Origin"); o != "" {
		return o == h.origin
	}
	return r.Header.Get("Sec-Fetch-Site") == "same-origin"
}

func (h *Handler) setCookie(w http.ResponseWriter, name, value string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: int(ttl.Seconds()),
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}

func (h *Handler) clearCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}
