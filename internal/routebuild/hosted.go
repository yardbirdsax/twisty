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
	probe     string
	proxies   []*net.IPNet
	ipHeader  string
	sharer    *sharer
	publicURL string
}

// hostedFlagsSet reports whether any hosted-only setting is present. Setting
// one without Hosted is an error, never a silent no-op: an operator who thinks
// auth is on must not get an open server.
func (p Params) hostedFlagsSet() bool {
	return p.PublicURL != "" || p.OIDCIssuer != "" || p.OIDCClientID != "" ||
		p.OIDCClientSecret != "" || p.CookieKey != "" || p.AccountKey != "" || p.InvitesPath != "" ||
		p.SessionLifetime != 0 || p.ListenAddr != "" || p.AdminAddr != "" || p.AllowPublicAdmin || p.ProbeAddr != "" || p.Debug || len(p.TrustedProxies) > 0 || p.ClientIPHeader != "" ||
		p.RoutesBucket != "" || p.RoutesTable != ""
}

// validateHosted names every missing or invalid hosted setting at once.
func (p Params) validateHosted() error {
	if !p.Hosted {
		return errors.New("hosted settings (--public-url, --oidc-*, --invites, --listen, --admin-addr, --allow-public-admin, --probe-addr, --session-lifetime, --trusted-proxy, --client-ip-header, --debug) require --hosted")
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
	if p.ProbeAddr != "" {
		if _, _, err := net.SplitHostPort(p.ProbeAddr); err != nil {
			return fmt.Errorf("invalid probe address %q: %w", p.ProbeAddr, err)
		}
		if p.ProbeAddr == p.ListenAddr || p.ProbeAddr == p.AdminAddr {
			return errors.New("--probe-addr must differ from --listen and --admin-addr")
		}
	}
	if (p.RoutesBucket != "") != (p.RoutesTable != "") {
		return errors.New("--routes-bucket and --routes-table must be set together")
	}
	if _, err := parseTrustedProxies(p.TrustedProxies); err != nil {
		return err
	}
	if (len(p.TrustedProxies) > 0) != (p.ClientIPHeader != "") {
		return errors.New("--trusted-proxy and --client-ip-header must be set together")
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
	tileSrc, err := tileImgSrc(p.TileURL)
	if err != nil {
		return nil, err
	}
	h, err := hostedauth.New(hostedauth.Config{
		Provider:        prov,
		TileImgSrc:      tileSrc,
		PublicURL:       p.PublicURL,
		SuccessRedirect: "/app",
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
	proxies, err := parseTrustedProxies(p.TrustedProxies)
	if err != nil {
		return nil, err
	}
	var sh *sharer
	if p.RoutesBucket != "" {
		if sh, err = newSharer(context.Background(), p.RoutesBucket, p.RoutesTable); err != nil {
			return nil, fmt.Errorf("--routes-bucket: %w", err)
		}
	}
	return &hostedRuntime{auth: h, allowlist: al, listen: p.ListenAddr, admin: p.AdminAddr, probe: p.ProbeAddr, proxies: proxies, ipHeader: p.ClientIPHeader, sharer: sh, publicURL: p.PublicURL}, nil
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

// Timeouts for the public listener. The stream route is exempt from the
// per-request write deadline (see limitRequests).
const (
	readTimeout   = 30 * time.Second
	idleTimeout   = 2 * time.Minute
	maxBodyBytes  = 4 << 20
	shutdownGrace = 25 * time.Second
)

var (
	readHeaderTimeout = 10 * time.Second
	writeTimeout      = 2 * time.Minute // per request, on non-stream routes
)

// limitRequests caps POST bodies and gives non-stream routes a write deadline.
// The segments stream is long-lived and is exempt. ReadTimeout needs no
// exemption: net/http clears the read deadline once the handler starts and
// the request has no body.
func limitRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/segments/stream" {
			http.NewResponseController(w).SetWriteDeadline(time.Now().Add(writeTimeout)) //nolint:errcheck
		}
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		}
		next.ServeHTTP(w, r)
	})
}

// newPublicServer builds the public http.Server around an already guarded handler.
func newPublicServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           diag.LoggingMiddleware(limitRequests(handler)),
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		IdleTimeout:       idleTimeout,
	}
}

// parseTrustedProxies parses --trusted-proxy CIDRs.
func parseTrustedProxies(cidrs []string) ([]*net.IPNet, error) {
	var nets []*net.IPNet
	for _, c := range cidrs {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			return nil, fmt.Errorf("invalid --trusted-proxy %q: %w", c, err)
		}
		nets = append(nets, n)
	}
	return nets, nil
}

// trustProxyClientIP replaces r.RemoteAddr with the client address from
// the configured header when the request's immediate peer is inside a trusted proxy
// CIDR. From any other peer, or with an empty list, the header is ignored. It
// must wrap the logging middleware so logs see the resolved address.
func trustProxyClientIP(trusted []*net.IPNet, header string, next http.Handler) http.Handler {
	if len(trusted) == 0 || header == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if peerTrusted(trusted, r.RemoteAddr) {
			if ip := clientFromChain(trusted, strings.Join(r.Header.Values(header), ",")); ip != "" {
				r.RemoteAddr = ip
			}
		}
		next.ServeHTTP(w, r)
	})
}

// clientFromChain walks the chain from the right, skipping trusted
// proxies, and returns the first other address. Entries further left can be
// forged by the client, so they are never reached. An unparseable entry, or a
// chain made only of trusted proxies, returns "" so the peer address stays.
func clientFromChain(trusted []*net.IPNet, header string) string {
	hops := strings.Split(header, ",")
	for i := len(hops) - 1; i >= 0; i-- {
		ip := net.ParseIP(strings.TrimSpace(hops[i]))
		if ip == nil {
			return ""
		}
		if !ipTrusted(trusted, ip) {
			return ip.String()
		}
	}
	return ""
}

func peerTrusted(trusted []*net.IPNet, remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ipTrusted(trusted, ip)
}

func ipTrusted(trusted []*net.IPNet, ip net.IP) bool {
	for _, n := range trusted {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// serve runs the public and admin listeners until one fails or ctx ends. On
// ctx end it closes open streams first, then drains in-flight requests.
func (h *hostedRuntime) serve(ctx context.Context, srv *buildServer, center geocode.Result) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go h.allowlist.Watch(ctx, 5*time.Second)

	// Request text must never reach the logs.
	geocode.Quiet = true

	pub, err := net.Listen("tcp", h.listen)
	if err != nil {
		return fmt.Errorf("cannot listen on %s: %w", h.listen, err)
	}
	adm, err := net.Listen("tcp", h.admin)
	if err != nil {
		pub.Close()
		return fmt.Errorf("cannot listen on admin address %s: %w", h.admin, err)
	}
	var probeLn net.Listener
	if h.probe != "" {
		if probeLn, err = net.Listen("tcp", h.probe); err != nil {
			pub.Close()
			adm.Close()
			return fmt.Errorf("cannot listen on probe address %s: %w", h.probe, err)
		}
		fmt.Fprintf(os.Stderr, "Hosted mode: probe listener on %s\n", probeLn.Addr())
	}
	fmt.Fprintf(os.Stderr, "Map centered on %s (%.5f, %.5f)\n", center.DisplayName, center.Lat, center.Lon)
	fmt.Fprintf(os.Stderr, "Hosted mode: public listener on %s, admin listener on %s\n", pub.Addr(), adm.Addr())

	srv.shutdown = make(chan struct{})
	srv.sharer = h.sharer
	srv.publicURL = h.publicURL
	publicSrv := newPublicServer(srv.hostedHandler(h.auth, h.allowlist.Role))
	publicSrv.Handler = trustProxyClientIP(h.proxies, h.ipHeader, publicSrv.Handler)
	publicSrv.RegisterOnShutdown(func() { close(srv.shutdown) })
	adminSrv := &http.Server{Handler: srv.adminHandler(), ReadHeaderTimeout: readHeaderTimeout}

	errc := make(chan error, 3)
	go func() { errc <- publicSrv.Serve(pub) }()
	go func() { errc <- adminSrv.Serve(adm) }()
	var probeSrv *http.Server
	if probeLn != nil {
		probeSrv = &http.Server{Handler: h.probeHandler(srv), ReadHeaderTimeout: readHeaderTimeout}
		go func() { errc <- probeSrv.Serve(probeLn) }()
	}
	select {
	case err = <-errc:
		publicSrv.Close()
		adminSrv.Close()
		if probeSrv != nil {
			probeSrv.Close()
		}
		return err
	case <-ctx.Done():
	}

	fmt.Fprintln(os.Stderr, "Shutting down")
	drain, stop := context.WithTimeout(context.Background(), shutdownGrace)
	defer stop()
	err = publicSrv.Shutdown(drain)
	if aerr := adminSrv.Shutdown(drain); err == nil {
		err = aerr
	}
	if probeSrv != nil {
		if perr := probeSrv.Shutdown(drain); err == nil {
			err = perr
		}
	}
	return err
}
