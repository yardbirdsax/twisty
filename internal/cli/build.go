package cli

import (
	"github.com/spf13/cobra"
	"github.com/yardbirdsax/twisty/internal/diag"
	"github.com/yardbirdsax/twisty/internal/routebuild"
	"github.com/yardbirdsax/twisty/internal/quality"
	"github.com/yardbirdsax/twisty/internal/route"
)

func newBuildCmd() *cobra.Command {
	var p routebuild.Params

	cmd := &cobra.Command{
		Use:           "build",
		Short:         "Interactively build a route on a map with live scoring",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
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
	return cmd
}
