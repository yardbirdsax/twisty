package routebuild

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/yardbirdsax/twisty/internal/diag"
	"github.com/yardbirdsax/twisty/internal/geocode"
	"github.com/yardbirdsax/twisty/internal/hostedauth"
)

// hostedRuntime is everything hosted mode needs, built and checked before any
// listener opens or any network call is made.
type hostedRuntime struct {
	auth      *hostedauth.Handler
	allowlist *hostedauth.Allowlist
	listen    string
	admin     string
}

// hostedFlagsSet reports whether any hosted-only setting is present. Setting
// one without Hosted is an error, never a silent no-op: an operator who thinks
// auth is on must not get an open server.
func (p Params) hostedFlagsSet() bool {
	return p.PublicURL != "" || p.OIDCIssuer != "" || p.OIDCClientID != "" ||
		p.OIDCClientSecret != "" || p.CookieKey != "" || p.AccountKey != "" || p.InvitesPath != "" ||
		p.SessionLifetime != 0 || p.ListenAddr != "" || p.AdminAddr != "" || p.AllowPublicAdmin
}

// validateHosted names every missing or invalid hosted setting at once.
func (p Params) validateHosted() error {
	if !p.Hosted {
		return errors.New("hosted settings (--public-url, --oidc-*, --invites, --listen, --admin-addr, --allow-public-admin, --session-lifetime) require --hosted")
	}
	var missing []string
	for _, f := range []struct{ flag, val string }{
		{"--public-url", p.PublicURL},
		{"--oidc-client-id", p.OIDCClientID},
		{"--oidc-client-secret", p.OIDCClientSecret},
		{"--oidc-cookie-key", p.CookieKey},
		{"--oidc-account-key", p.AccountKey},
		{"--invites", p.InvitesPath},
		{"--listen", p.ListenAddr},
		{"--admin-addr", p.AdminAddr},
	} {
		if f.val == "" {
			missing = append(missing, f.flag)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("hosted mode requires %s", strings.Join(missing, ", "))
	}
	if p.SessionLifetime < 0 {
		return errors.New("--session-lifetime must not be negative")
	}
	for _, a := range []string{p.ListenAddr, p.AdminAddr} {
		if _, _, err := net.SplitHostPort(a); err != nil {
			return fmt.Errorf("invalid listen address %q: %w", a, err)
		}
	}
	if p.ListenAddr == p.AdminAddr {
		return errors.New("--listen and --admin-addr must differ: the admin listener must not share the public one")
	}
	// pprof and tile debugging have no authentication, so the admin listener
	// stays on loopback unless the operator opts in explicitly.
	if !p.AllowPublicAdmin {
		if err := diag.RequireLoopback(p.AdminAddr); err != nil {
			return fmt.Errorf("--admin-addr: %w (pass --allow-public-admin to bind a private non-loopback address)", err)
		}
	}
	return nil
}

func newHostedRuntime(p Params) (*hostedRuntime, error) {
	if err := p.validateHosted(); err != nil {
		return nil, err
	}
	key, err := base64.StdEncoding.DecodeString(p.CookieKey)
	if err != nil {
		return nil, fmt.Errorf("--oidc-cookie-key must be base64: %w", err)
	}
	accountKey, err := base64.StdEncoding.DecodeString(p.AccountKey)
	if err != nil {
		return nil, fmt.Errorf("--oidc-account-key must be base64: %w", err)
	}
	// Refuses an empty or invalid file: there is no good list to fall back to.
	al, err := hostedauth.LoadAllowlist(p.InvitesPath, slog.Default())
	if err != nil {
		return nil, fmt.Errorf("--invites: %w", err)
	}
	prov := hostedauth.Google(p.OIDCClientID, p.OIDCClientSecret)
	if p.OIDCIssuer != "" {
		prov = hostedauth.Provider{
			Name:         "oidc",
			Issuer:       p.OIDCIssuer,
			ClientID:     p.OIDCClientID,
			ClientSecret: p.OIDCClientSecret,
			Scopes:       []string{"openid", "email"},
		}
	}
	h, err := hostedauth.New(hostedauth.Config{
		Provider:        prov,
		PublicURL:       p.PublicURL,
		CookieKey:       key,
		AccountKey:      accountKey,
		SessionLifetime: p.SessionLifetime,
		Authorize:       al.Authorize,
		Revalidate:      al.Revalidate,
		Epoch:           al.Epoch,
	})
	if err != nil {
		return nil, err
	}
	return &hostedRuntime{auth: h, allowlist: al, listen: p.ListenAddr, admin: p.AdminAddr}, nil
}

// adminHandler serves the routes that must never be public: the load-balancer
// liveness check, pprof and tile debugging. It deliberately registers nothing
// on a mux, so these routes cannot leak onto the public mux or its policy.
func (s *buildServer) adminHandler() http.Handler {
	pprof := diag.PprofHandler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/health":
			s.handleHealth(w, r)
		case r.URL.Path == "/api/debug/tiles":
			s.handleDebugTiles(w, r)
		case strings.HasPrefix(r.URL.Path, "/debug/pprof/"):
			pprof.ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	})
}

// serve runs the public and admin listeners until one fails.
func (h *hostedRuntime) serve(srv *buildServer, center geocode.Result) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go h.allowlist.Watch(ctx, 5*time.Second)

	pub, err := net.Listen("tcp", h.listen)
	if err != nil {
		return fmt.Errorf("cannot listen on %s: %w", h.listen, err)
	}
	adm, err := net.Listen("tcp", h.admin)
	if err != nil {
		pub.Close()
		return fmt.Errorf("cannot listen on admin address %s: %w", h.admin, err)
	}
	fmt.Fprintf(os.Stderr, "Map centered on %s (%.5f, %.5f)\n", center.DisplayName, center.Lat, center.Lon)
	fmt.Fprintf(os.Stderr, "Hosted mode: public listener on %s, admin listener on %s\n", pub.Addr(), adm.Addr())

	// No write timeouts: the segment stream and pprof profiles are long-lived.
	publicSrv := &http.Server{
		Handler:           diag.LoggingMiddleware(srv.hostedHandler(h.auth, h.allowlist.Role)),
		ReadHeaderTimeout: 10 * time.Second,
	}
	adminSrv := &http.Server{Handler: srv.adminHandler(), ReadHeaderTimeout: 10 * time.Second}

	errc := make(chan error, 2)
	go func() { errc <- publicSrv.Serve(pub) }()
	go func() { errc <- adminSrv.Serve(adm) }()
	err = <-errc
	publicSrv.Close()
	adminSrv.Close()
	return err
}
