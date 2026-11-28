package cli

import (
	"context"
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"github.com/yardbirdsax/twisty/internal/gpx"
)

func newGpxCmd(googleAPIKey string) *cobra.Command {
	var mapsURL string
	var outPath string

	cmd := &cobra.Command{
		Use:   "gpx",
		Short: "Export a Google Maps driving route as a GPX file",
		Long: `Export a driving route from a Google Maps shared link as a GPX file
for use in offline navigation applications like OSMAnd.

AUTHENTICATION:

The first time you run this command, you will be prompted to authenticate
with Google via a browser window. Your credentials will be securely stored
for future use (in the system keychain on macOS). You will not need to
re-authenticate for 24 hours under normal use.

FLAGS:

  --maps-url (required)
    Google Maps shared link. Supported formats:
      https://maps.app.goo.gl/abc123
      https://maps.google.com/maps/dir/origin/destination

  --out (required)
    Output file path for the GPX file.

EXAMPLES:

  # Convert a simple route
  twisty gpx --maps-url "https://maps.app.goo.gl/abc123" --out my-route.gpx

  # Convert a route with multiple stops
  twisty gpx \
    --maps-url "https://maps.google.com/maps/dir/Home/Stop1/Work" \
    --out commute.gpx

LIMITATIONS:

  Only driving routes are supported.
  If multiple route options exist in Google Maps, the primary route is used.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runGpx(cmd.Context(), googleAPIKey, mapsURL, outPath)
		},
	}

	cmd.Flags().StringVar(&mapsURL, "maps-url", "", "Google Maps shared link URL (required)")
	cmd.Flags().StringVar(&outPath, "out", "", "Output GPX file path (required)")
	cmd.MarkFlagRequired("maps-url") //nolint:errcheck
	cmd.MarkFlagRequired("out")      //nolint:errcheck

	return cmd
}

func runGpx(ctx context.Context, apiKey, mapsURL, outPath string) error {
	if apiKey == "" {
		return fmt.Errorf("no Google API key configured; rebuild with make build")
	}

	service := gpx.NewService(apiKey)

	fmt.Fprintln(os.Stderr, "Converting Google Maps route to GPX...")

	if err := service.ConvertToFile(ctx, mapsURL, outPath); err != nil {
		return err
	}

	fmt.Fprintf(os.Stderr, "Route exported: %s\n", outPath)
	return nil
}
