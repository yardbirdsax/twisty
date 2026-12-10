package cli

import (
	"github.com/spf13/cobra"
)

// NewRootCmd builds the twisty root command. googleAPIKey is the build-time
// Routes API key used by the gpx command.
func NewRootCmd(googleAPIKey string) *cobra.Command {
	cmd := &cobra.Command{
		Use:           "twisty",
		Short:         "Twisty — motorcycle route finder",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	cmd.AddCommand(
		newRouteCmd(),
		newFetchCmd(),
		newScoreCmd(),
		newRandomCmd(),
		newOverpassCmd(),
		newValhallaCmd(),
		newUpdateCmd(),
		newGpxCmd(googleAPIKey),
		newDiagCmd(),
		newBuildCmd(),
		newReplayCmd(),
	)
	return cmd
}
