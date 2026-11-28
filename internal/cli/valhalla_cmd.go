package cli

import (
	"github.com/spf13/cobra"

	"github.com/yardbirdsax/twisty/internal/update"
)

func newValhallaCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "valhalla",
		Short:         "Manage a local Valhalla routing server via Docker",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	cmd.AddCommand(
		newValhallaStartCmd(),
		newValhallaStopCmd(),
		newValhallaStatusCmd(),
		newValhallaCleanCmd(),
		newValhallaLogsCmd(),
	)
	return cmd
}

func newValhallaStartCmd() *cobra.Command {
	var (
		regions string
		port    int
		dataDir string
	)
	cmd := &cobra.Command{
		Use:           "start",
		Short:         "Start the local Valhalla routing server",
		PreRunE:       refuseDuringUpdate,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return update.RunValhallaStart(regions, port, dataDir, cmd.ErrOrStderr())
		},
	}
	f := cmd.Flags()
	f.StringVar(&regions, "regions", "", "Comma-separated Geofabrik region paths (e.g. north-america/us/tennessee)")
	f.IntVar(&port, "port", update.DefaultValhallaPort, "Port to expose the Valhalla API on")
	f.StringVar(&dataDir, "data-dir", "", "Directory for Valhalla data files")
	return cmd
}

func newValhallaStopCmd() *cobra.Command {
	return &cobra.Command{
		Use:           "stop",
		Short:         "Stop the local Valhalla routing server",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return update.RunValhallaStop(cmd.ErrOrStderr())
		},
	}
}

func newValhallaStatusCmd() *cobra.Command {
	var (
		port    int
		dataDir string
	)
	cmd := &cobra.Command{
		Use:           "status",
		Short:         "Show status of the local Valhalla routing server",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return update.RunValhallaStatus(port, dataDir, cmd.ErrOrStderr())
		},
	}
	cmd.Flags().IntVar(&port, "port", update.DefaultValhallaPort, "Port the Valhalla server is running on")
	cmd.Flags().StringVar(&dataDir, "data-dir", "", "Directory for Valhalla data files")
	return cmd
}

func newValhallaCleanCmd() *cobra.Command {
	var dataDir string
	cmd := &cobra.Command{
		Use:           "clean",
		Short:         "Stop the container and remove all Valhalla data",
		PreRunE:       refuseDuringUpdate,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return update.RunValhallaClean(dataDir, cmd.ErrOrStderr())
		},
	}
	cmd.Flags().StringVar(&dataDir, "data-dir", "", "Directory for Valhalla data files")
	return cmd
}

func newValhallaLogsCmd() *cobra.Command {
	var lines int
	cmd := &cobra.Command{
		Use:           "logs",
		Short:         "Stream logs from the Valhalla routing server container",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return update.RunValhallaLogs(lines)
		},
	}
	cmd.Flags().IntVar(&lines, "lines", 0, "Number of log lines to show (0 = follow)")
	return cmd
}
