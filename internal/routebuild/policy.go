package routebuild

import (
	"net/http"

	"github.com/yardbirdsax/twisty/internal/hostedauth"
	"github.com/yardbirdsax/twisty/internal/metrics"
)

// hostedPolicy is the access rule for every mux pattern, applied in hosted
// mode. A route missing here is denied, and the coverage test fails.
var hostedPolicy = hostedauth.Policy{
	"/":                     hostedauth.RuleSession,
	"GET /{$}":              hostedauth.RulePublic,
	"GET /docs":             hostedauth.RulePublic,
	"GET /docs/{$}":         hostedauth.RulePublic,
	"GET /docs/{page}":      hostedauth.RulePublic,
	"GET /app":              hostedauth.RuleSession,
	"/static/":              hostedauth.RuleSession,
	"/static/config.js":     hostedauth.RuleSession,
	"GET /api/session":      hostedauth.RuleSession,
	"/api/route-leg":        hostedauth.RuleSession,
	"/api/score":            hostedauth.RuleSession,
	"/api/score/viewport":   hostedauth.RuleSession,
	"/api/export":           hostedauth.RuleSession,
	"/api/segments":         hostedauth.RuleSession,
	"/api/segments/stream":  hostedauth.RuleSession,
	"/api/road-segments":    hostedauth.RuleSession,
	"/api/tiles":            hostedauth.RuleSession,
	"/api/geocode":          hostedauth.RuleSession,
	"/api/reverse-geocode":  hostedauth.RuleSession,
	"POST /api/share":       hostedauth.RuleSession,
	"GET /api/route/{id}":   hostedauth.RuleSession,
	"GET /r/{id}":           hostedauth.RuleSession,
	"GET /r/{id}/gpx":       hostedauth.RulePublic,
	"/api/refresh-viewport": hostedauth.RuleOperator,
	"/api/health":           hostedauth.RulePrivate,
	"/api/debug/tiles":      hostedauth.RulePrivate,
}.Merge(hostedauth.AuthRoutes)

// hostedMux is newMux plus the public pages (landing at /, docs at /docs/),
// the editor at /app, and the sign-in surface: the login page and the auth
// handler's routes. The guard must wrap this mux, not newMux, or /login and
// /auth/* fall through to "/" (a session route) and sign-in can never start.
func (s *buildServer) hostedMux(h *hostedauth.Handler) *http.ServeMux {
	mux := s.newMux()
	mux.HandleFunc("GET /{$}", handleLanding)            // literal: the coverage test scans for it
	mux.HandleFunc("GET /docs", handleDocs)              // literal: the coverage test scans for it
	mux.HandleFunc("GET /docs/{$}", handleDocs)          // literal: the coverage test scans for it
	mux.HandleFunc("GET /docs/{page}", handleDocs)       // literal: the coverage test scans for it
	mux.HandleFunc("GET /app", s.handleIndex)            // literal: the coverage test scans for it
	mux.HandleFunc("GET /login", hostedauth.LoginPage)   // literal: the coverage test scans for it
	mux.HandleFunc("GET /api/session", h.Account)        // literal: the coverage test scans for it
	mux.HandleFunc("POST /api/share", s.handleShare(h))  // literal: the coverage test scans for it
	mux.HandleFunc("GET /api/route/{id}", s.handleRoute) // literal: the coverage test scans for it
	mux.HandleFunc("GET /r/{id}", s.handleSharedPage)    // literal: the coverage test scans for it
	mux.HandleFunc("GET /r/{id}/gpx", s.handleSharedGPX) // literal: the coverage test scans for it
	h.Register(mux)
	return mux
}

// hostedHandler is the guarded handler served on the public listener. It also
// marks the editor page as hosted, so it shows sign-out and ends its session
// on a 401.
func (s *buildServer) hostedHandler(h *hostedauth.Handler, role func(hostedauth.Session) string) http.Handler {
	// Open segment streams re-validate the session (expiry, allowlist, epoch).
	s.sessionCheck = func(r *http.Request) error {
		_, err := h.Validate(r)
		return err
	}
	s.hosted = true
	mux := s.hostedMux(h)
	return metrics.InstrumentHTTP(mux, h.Guard(mux, hostedPolicy, role))
}
