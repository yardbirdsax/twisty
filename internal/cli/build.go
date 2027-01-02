package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/yardbirdsax/twisty/internal/diag"
	"github.com/yardbirdsax/twisty/internal/geocode"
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
			if err := applyHostedSecrets(&p); err != nil {
				return err
			}
			p.OnCenterResolved = func(center geocode.Result) {
				printResolution(cmd.OutOrStdout(), p.Address, "Center", center)
			}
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
	f.StringVar(&p.NominatimURL, "nominatim-url", geocode.DefaultBaseURL, "Nominatim geocoding API base URL")
	f.StringVar(&p.NominatimContact, "nominatim-contact", "", "Contact address (email or URL) added to the Nominatim User-Agent, as the public instance's usage policy asks")
	f.StringVar(&p.GeocodeBounds, "geocode-bounds", "", `Restrict address search to "minLon,minLat,maxLon,maxLat" (hosted default: Pennsylvania, `+geocode.PennsylvaniaBounds+`)`)
	f.StringVar(&p.TileURL, "tile-url", routebuild.DefaultTileURL, "Map tile URL template with {z}, {x}, {y} and optionally {s}")
	f.StringVar(&p.TileAttribution, "tile-attribution", routebuild.DefaultTileAttribution, "Attribution text (HTML) shown on the map")
	f.StringVar(&p.PprofAddr, "pprof-addr", diag.DefaultPprofAddr, `Loopback address for the pprof server; "off" disables it`)
	f.StringVar(&p.DiagDir, "diag-dir", "", "Directory for automatic high-CPU captures (default: ~/.twisty/diag/)")

	f.StringVar(&p.RecordPath, "record-requests", "", "Append every /api/* request to this JSONL file for later `twisty replay` (local mode only)")

	f.BoolVar(&p.Hosted, "hosted", false, "Serve publicly with invite-only OIDC sign-in (requires the flags below)")
	f.StringVar(&p.PublicURL, "public-url", "", "Hosted: externally visible https origin, e.g. https://twisty.example")
	f.StringVar(&p.OIDCIssuer, "oidc-issuer", "", "Hosted: OIDC issuer URL (default: Google)")
	f.StringVar(&p.OIDCClientID, "oidc-client-id", "", "Hosted: OIDC client ID")
	f.StringVar(&p.OIDCClientSecret, "oidc-client-secret", "", "Hosted: OIDC client secret (rejected on the command line; use env TWISTY_OIDC_CLIENT_SECRET or TWISTY_OIDC_CLIENT_SECRET_FILE)")
	f.StringVar(&p.CookieKey, "oidc-cookie-key", "", "Hosted: base64 of 32 random bytes for session cookies (rejected on the command line; use env TWISTY_OIDC_COOKIE_KEY or TWISTY_OIDC_COOKIE_KEY_FILE)")
	f.StringVar(&p.AccountKey, "oidc-account-key", "", "Hosted: base64 of 32 random bytes, separate from the cookie key, for opaque account ids (rejected on the command line; use env TWISTY_OIDC_ACCOUNT_KEY or TWISTY_OIDC_ACCOUNT_KEY_FILE)")
	f.StringVar(&p.InvitesPath, "invites", "", "Hosted: invite allowlist file (must contain at least one entry)")
	f.DurationVar(&p.SessionLifetime, "session-lifetime", 0, "Hosted: absolute session lifetime (default 12h)")
	f.StringVar(&p.ListenAddr, "listen", "", "Hosted: public listen address, e.g. :8080")
	f.StringVar(&p.AdminAddr, "admin-addr", "", "Hosted: private listen address for health, pprof and debug routes (loopback unless --allow-public-admin), e.g. 127.0.0.1:8081")
	f.BoolVar(&p.AllowPublicAdmin, "allow-public-admin", false, "Hosted: allow --admin-addr on a non-loopback address (e.g. a private network for a load balancer). The admin listener has no authentication")
	f.StringVar(&p.ProbeAddr, "probe-addr", "", "Hosted: optional listen address for a health-only listener serving /healthz and /readyz, safe to bind on the pod IP for kubelet probes, e.g. :8082")
	f.BoolVar(&p.Debug, "debug", false, "Hosted: honor -v. Without it hosted mode ignores -v, since debug logs can carry request detail")
	f.StringSliceVar(&p.TrustedProxies, "trusted-proxy", nil, "Hosted: CIDR of a reverse proxy trusted to set --client-ip-header; repeatable. Requires --client-ip-header")
	f.StringVar(&p.ClientIPHeader, "client-ip-header", "", "Hosted: header carrying the client address chain (e.g. X-Forwarded-For), honored only from --trusted-proxy peers. Requires --trusted-proxy")
	f.StringVar(&p.RoutesBucket, "routes-bucket", "", "Hosted: S3 bucket for shared route bodies; AWS credentials come from the standard AWS environment. Requires --routes-table")
	f.StringVar(&p.RoutesTable, "routes-table", "", "Hosted: DynamoDB table for shared route links. Requires --routes-bucket")
	return cmd
}

// applyHostedSecrets fills hosted secrets from the environment or, for
// Kubernetes Secret mounts, from the file named by NAME_FILE. Secrets on the
// command line are rejected: they show up in ps output. It runs only under
// --hosted: a stray variable must not turn a plain local build into a
// half-configured hosted one.
func applyHostedSecrets(p *routebuild.Params) error {
	if !p.Hosted {
		return nil
	}
	for _, s := range []struct {
		flag, env string
		dst       *string
	}{
		{"--oidc-client-secret", "TWISTY_OIDC_CLIENT_SECRET", &p.OIDCClientSecret},
		{"--oidc-cookie-key", "TWISTY_OIDC_COOKIE_KEY", &p.CookieKey},
		{"--oidc-account-key", "TWISTY_OIDC_ACCOUNT_KEY", &p.AccountKey},
	} {
		if *s.dst != "" {
			return fmt.Errorf("%s must not be given on the command line; set %s or %s_FILE", s.flag, s.env, s.env)
		}
		value, file := os.Getenv(s.env), os.Getenv(s.env+"_FILE")
		if value != "" && file != "" {
			return fmt.Errorf("set only one of %s and %s_FILE", s.env, s.env)
		}
		if file != "" {
			b, err := os.ReadFile(file)
			if err != nil {
				return fmt.Errorf("%s_FILE: %w", s.env, err)
			}
			value = strings.TrimSpace(string(b))
		}
		*s.dst = value
	}
	return nil
}
