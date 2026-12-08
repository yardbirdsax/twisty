package cli

import (
	"os"

	"github.com/spf13/cobra"
	"github.com/yardbirdsax/twisty/internal/diag"
	"github.com/yardbirdsax/twisty/internal/quality"
	"github.com/yardbirdsax/twisty/internal/route"
	"github.com/yardbirdsax/twisty/internal/routebuild"
)

func newBuildCmd() *cobra.Command {
	var p routebuild.Params

	cmd := &cobra.Command{
		Use:           "build",
		Short:         "Interactively build a route on a map with live scoring",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			applyHostedEnv(&p)
			return routebuild.Run(p)
		},
	}
	f := cmd.Flags()
	f.StringVar(&p.Address, "address", "", "Center address for initial map view (required)")
	f.IntVar(&p.Port, "port", 8080, "Port for the local web server")
	f.StringVar(&p.OverpassURL, "overpass-url", quality.OverpassBaseURL, "Overpass API endpoint URL")
	f.StringVar(&p.CacheDir, "cache-dir", "", "Overpass tile cache directory (default: ~/.twisty/cache/overpass/)")
	f.Float64Var(&p.TileSize, "tile-size", 0.1, "Tile size in degrees")
	f.StringVar(&p.FetchDelay, "fetch-delay", "", "Delay between tile fetches (e.g. 500ms, 2s); default 1s")
	f.BoolVar(&p.Verbose, "v", false, "Enable verbose logging to stderr")
	f.StringVar(&p.ValhallaURL, "valhalla-url", route.ValhallaBaseURL, "Valhalla routing API URL")
	f.StringVar(&p.PprofAddr, "pprof-addr", diag.DefaultPprofAddr, `Loopback address for the pprof server; "off" disables it`)
	f.StringVar(&p.DiagDir, "diag-dir", "", "Directory for automatic high-CPU captures (default: ~/.twisty/diag/)")

	f.BoolVar(&p.Hosted, "hosted", false, "Serve publicly with invite-only OIDC sign-in (requires the flags below)")
	f.StringVar(&p.PublicURL, "public-url", "", "Hosted: externally visible https origin, e.g. https://twisty.example")
	f.StringVar(&p.OIDCIssuer, "oidc-issuer", "", "Hosted: OIDC issuer URL (default: Google)")
	f.StringVar(&p.OIDCClientID, "oidc-client-id", "", "Hosted: OIDC client ID")
	f.StringVar(&p.OIDCClientSecret, "oidc-client-secret", "", "Hosted: OIDC client secret (prefer env TWISTY_OIDC_CLIENT_SECRET)")
	f.StringVar(&p.CookieKey, "oidc-cookie-key", "", "Hosted: base64 of 32 random bytes for session cookies (prefer env TWISTY_OIDC_COOKIE_KEY)")
	f.StringVar(&p.AccountKey, "oidc-account-key", "", "Hosted: base64 of 32 random bytes, separate from the cookie key, for opaque account ids (prefer env TWISTY_OIDC_ACCOUNT_KEY)")
	f.StringVar(&p.InvitesPath, "invites", "", "Hosted: invite allowlist file (must contain at least one entry)")
	f.DurationVar(&p.SessionLifetime, "session-lifetime", 0, "Hosted: absolute session lifetime (default 12h)")
	f.StringVar(&p.ListenAddr, "listen", "", "Hosted: public listen address, e.g. :8080")
	f.StringVar(&p.AdminAddr, "admin-addr", "", "Hosted: private listen address for health, pprof and debug routes (loopback unless --allow-public-admin), e.g. 127.0.0.1:8081")
	f.BoolVar(&p.AllowPublicAdmin, "allow-public-admin", false, "Hosted: allow --admin-addr on a non-loopback address (e.g. a private network for a load balancer). The admin listener has no authentication")
	return cmd
}

// applyHostedEnv fills hosted secrets from the environment so they stay out
// of ps output. It runs only under --hosted: a stray variable must not turn a
// plain local build into a half-configured hosted one.
func applyHostedEnv(p *routebuild.Params) {
	if !p.Hosted {
		return
	}
	if p.OIDCClientSecret == "" {
		p.OIDCClientSecret = os.Getenv("TWISTY_OIDC_CLIENT_SECRET")
	}
	if p.CookieKey == "" {
		p.CookieKey = os.Getenv("TWISTY_OIDC_COOKIE_KEY")
	}
	if p.AccountKey == "" {
		p.AccountKey = os.Getenv("TWISTY_OIDC_ACCOUNT_KEY")
	}
}
