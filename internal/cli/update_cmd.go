package cli

import (
	"context"
	"io"

	"github.com/spf13/cobra"

	"github.com/yardbirdsax/twisty/internal/update"
)

// updateRunner executes an update with the given options and locations, writing
// user-facing output to out. The production runner is update.Run; tests inject
// a capturing runner to check flag mapping.
type updateRunner func(ctx context.Context, opts update.UpdateOptions, loc update.UpdateLocations, out io.Writer) error

func newUpdateCmd() *cobra.Command {
	return newUpdateCmdWith(update.Run)
}

func newUpdateCmdWith(run updateRunner) *cobra.Command {
	var opts update.UpdateOptions
	var loc update.UpdateLocations
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Refresh the local Overpass and Valhalla data for the regions already loaded",
		Long: "Checks Geofabrik for each region already loaded by `overpass start` / " +
			"`valhalla start` and reports which changed. Never adds regions; use " +
			"`start --regions` for that.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return run(cmd.Context(), opts, loc, cmd.ErrOrStderr())
		},
	}
	f := cmd.Flags()
	f.StringVar(&opts.Only, "only", "", "Limit to one service: overpass or valhalla")
	f.BoolVar(&opts.Force, "force", false, "Treat every region as changed, skipping the upstream comparison")
	f.BoolVar(&opts.DryRun, "dry-run", false, "Report what would happen without modifying anything")
	f.BoolVar(&opts.Verbose, "verbose", false, "Log each step with timings to stderr")
	f.BoolVar(&opts.InPlace, "in-place", false, "Re-import Overpass in place (full downtime) instead of staging")
	f.StringVar(&loc.CacheDir, "cache-dir", "", "Overpass tile cache directory to clear after an Overpass refresh (default: ~/.twisty/cache/overpass/)")
	cmd.PersistentFlags().StringVar(&loc.DataDir, "data-dir", "", "Base directory holding the overpass/ and valhalla/ data directories (default: ~/.twisty)")
	cmd.AddCommand(newUpdateBackfillCmd(&loc))
	return cmd
}
