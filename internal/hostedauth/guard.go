package hostedauth

import (
	_ "embed"
	"net/http"
	"strings"
)

// Rule is the access rule for one route pattern.
type Rule int

const (
	// RuleDeny is the zero value: a route with no explicit rule is denied.
	RuleDeny Rule = iota
	// RulePublic needs no session. Only the sign-in routes are public.
	RulePublic
	// RuleSession needs a valid, current session.
	RuleSession
	// RuleOperator needs a session whose invite role is "operator".
	RuleOperator
	// RulePrivate is never served on the public listener (404).
	RulePrivate
)

func (r Rule) String() string {
	switch r {
	case RulePublic:
		return "public"
	case RuleSession:
		return "session"
	case RuleOperator:
		return "operator"
	case RulePrivate:
		return "private"
	}
	return "deny"
}

// OperatorRole is the invite role that satisfies RuleOperator.
const OperatorRole = "operator"

// LoginPath is the signed-out sign-in page.
const LoginPath = "/login"

// AuthRoutes is the rule for every route Handler.Register and LoginPage mount.
// Merge it into the application's policy table.
var AuthRoutes = map[string]Rule{
	"GET " + LoginPath:   RulePublic,
	"GET /auth/login":    RulePublic,
	"GET /auth/callback": RulePublic,
	"POST /auth/logout":  RuleSession,
}

// Policy maps a ServeMux pattern, exactly as registered, to its rule.
type Policy map[string]Rule

// Merge returns a new Policy holding p plus every entry of others.
func (p Policy) Merge(others ...map[string]Rule) Policy {
	out := Policy{}
	for k, v := range p {
		out[k] = v
	}
	for _, o := range others {
		for k, v := range o {
			out[k] = v
		}
	}
	return out
}

// DefaultTileImgSrc is the CSP img-src source for the default OpenStreetMap tiles.
const DefaultTileImgSrc = "https://tile.openstreetmap.org"

func buildEditorCSP(tileImgSrc string) string {
	return "default-src 'none'; script-src 'self'; " +
		"style-src 'self' 'unsafe-inline'; " +
		"img-src 'self' data: " + tileImgSrc + "; " +
		"connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
}

const (
	loginCSP = "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
)

//go:embed static/login.html
var loginHTML string

// LoginPage serves the sign-in page: inline CSS, no scripts, no map code.
func LoginPage(w http.ResponseWriter, r *http.Request) {
	page := loginHTML
	msg := ""
	if r.URL.Query().Get("error") != "" {
		msg = `<p class="error">Sign-in failed. Make sure you use the invited account.</p>`
	}
	page = strings.Replace(page, "<!--ERROR-->", msg, 1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", loginCSP)
	_, _ = w.Write([]byte(page))
}

// Guard returns a handler that enforces policy in front of mux. The route a
// request belongs to is resolved by mux itself, so the guard and the router
// can never disagree; a matched pattern with no policy entry is denied.
// Role reports a session's invite role; it is only called for RuleOperator.
func (h *Handler) Guard(mux *http.ServeMux, policy Policy, role func(Session) string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setSecurityHeaders(w, h.editorCSP)
		_, pattern := mux.Handler(r)
		rule := policy[pattern]

		// Mutating requests must be same-origin and carry the custom header,
		// whatever the route (even before we know the caller's identity).
		if !safeMethod(r.Method) && rule != RulePrivate && rule != RuleDeny {
			if !h.SameOrigin(r) || r.Header.Get(CSRFHeader) == "" {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
		}

		switch rule {
		case RulePublic:
			mux.ServeHTTP(w, r)
		case RuleSession, RuleOperator:
			s, err := h.Validate(r)
			if err != nil {
				h.deny(w, r)
				return
			}
			if rule == RuleOperator && (role == nil || role(s) != OperatorRole) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			mux.ServeHTTP(w, r)
		default: // RulePrivate, RuleDeny and anything unknown
			http.NotFound(w, r)
		}
	})
}

// deny answers a signed-out request: a redirect for page loads, a bare 401
// for everything else, so API responses leak nothing.
func (h *Handler) deny(w http.ResponseWriter, r *http.Request) {
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
		!strings.HasPrefix(r.URL.Path, "/api/") &&
		strings.Contains(r.Header.Get("Accept"), "text/html") {
		if sharedLinkPath.MatchString(r.URL.Path) {
			h.setCookie(w, returnCookie, r.URL.Path, flowTTL)
		}
		http.Redirect(w, r, LoginPath, http.StatusFound)
		return
	}
	w.WriteHeader(http.StatusUnauthorized)
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

func setSecurityHeaders(w http.ResponseWriter, csp string) {
	hd := w.Header()
	hd.Set("Cache-Control", "no-store")
	hd.Set("Content-Security-Policy", csp)
	hd.Set("X-Frame-Options", "DENY")
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Referrer-Policy", "strict-origin-when-cross-origin")
}
