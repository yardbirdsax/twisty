package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/yardbirdsax/twisty/internal/update"
)

func newOverpassCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "overpass",
		Short:         "Manage a local Overpass API instance via Docker",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	cmd.AddCommand(
		newOverpassStartCmd(),
		newOverpassStopCmd(),
		newOverpassStatusCmd(),
		newOverpassCleanCmd(),
		newOverpassLogsCmd(),
		newOverpassBuildCmd(),
	)
	return cmd
}

func newOverpassStartCmd() *cobra.Command {
	var (
		regions    string
		port       int
		dataDir    string
		cpuprofile string
		flushSize  int
	)
	cmd := &cobra.Command{
		Use:           "start",
		Short:         "Start the local Overpass API container",
		PreRunE:       refuseDuringUpdate,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("flush-size") && flushSize <= 0 {
				return fmt.Errorf("--flush-size must be a positive integer, got %d", flushSize)
			}
			return update.RunOverpassStart(regions, port, dataDir, cpuprofile, flushSize, cmd.ErrOrStderr())
		},
	}
	f := cmd.Flags()
	f.StringVar(&regions, "regions", "", "Comma-separated Geofabrik region paths (e.g. north-america/us/new-york)")
	f.IntVar(&port, "port", update.DefaultOverpassPort, "Port to expose the Overpass API on")
	f.StringVar(&dataDir, "data-dir", "", "Directory for Overpass data files")
	f.StringVar(&cpuprofile, "cpuprofile", "", "Write CPU profile to this path (scoped to PBF conversion)")
	f.IntVar(&flushSize, "flush-size", 0, "Overpass import flush size; lower uses less memory but imports slower (default: Overpass default)")
	return cmd
}

func newOverpassStopCmd() *cobra.Command {
	return &cobra.Command{
		Use:           "stop",
		Short:         "Stop the local Overpass API container",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return update.RunOverpassStop(cmd.ErrOrStderr())
		},
	}
}

func newOverpassStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:           "status",
		Short:         "Show status of the local Overpass API container",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return update.RunOverpassStatus(cmd.ErrOrStderr())
		},
	}
}

func newOverpassCleanCmd() *cobra.Command {
	var dataDir string
	cmd := &cobra.Command{
		Use:           "clean",
		Short:         "Stop the container and remove all Overpass data",
		PreRunE:       refuseDuringUpdate,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return update.RunOverpassClean(dataDir, cmd.ErrOrStderr())
		},
	}
	cmd.Flags().StringVar(&dataDir, "data-dir", "", "Directory for Overpass data files")
	return cmd
}

func newOverpassLogsCmd() *cobra.Command {
	var lines int
	cmd := &cobra.Command{
		Use:           "logs",
		Short:         "Stream logs from the Overpass API container",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return update.RunOverpassLogs(lines)
		},
	}
	cmd.Flags().IntVar(&lines, "lines", 0, "Number of log lines to show (0 = follow)")
	return cmd
}

func newOverpassBuildCmd() *cobra.Command {
	var srcDir string
	cmd := &cobra.Command{
		Use:           "build",
		Short:         "Build the Overpass API Docker image from source",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return update.RunOverpassBuild(srcDir, cmd.ErrOrStderr())
		},
	}
	cmd.Flags().StringVar(&srcDir, "src-dir", "", "Directory for Overpass source files (default: data-dir/overpass-src)")
	return cmd
}
