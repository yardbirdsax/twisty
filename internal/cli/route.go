package cli

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/spf13/cobra"
	"github.com/yardbirdsax/twisty/internal/geocode"
	"github.com/yardbirdsax/twisty/internal/gpx"
	"github.com/yardbirdsax/twisty/internal/quality"
	"github.com/yardbirdsax/twisty/internal/route"
)

// ─── execRoute ────────────────────────────────────────────────────────────────

type execRouteParams struct {
	origin      string
	dest        string
	twist       float64
	out         string
	showAll     bool
	verbose     bool
	overpassURL string
	stderr      io.Writer
}

func execRoute(p execRouteParams) error {
	stderr := p.stderr
	if stderr == nil {
		stderr = os.Stderr
	}

	var logger *slog.Logger
	if p.verbose {
		handler := slog.NewTextHandler(stderr, &slog.HandlerOptions{
			Level: slog.LevelDebug,
		})
		logger = slog.New(handler)
	} else {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	pipelineStart := time.Now()

	if p.origin == "" || p.dest == "" {
		return fmt.Errorf("-origin and -dest are required")
	}

	if p.twist < 0.0 || p.twist > 1.0 {
		return fmt.Errorf("-twist must be between 0.0 and 1.0")
	}

	// Stage 1: Resolve origin
	done := stageTimer(logger, "geocode-origin")
	originResult, err := geocode.Resolve(p.origin, "Origin")
	if err != nil {
		return fmt.Errorf("resolving origin: %w", err)
	}
	done("result", originResult.DisplayName)

	// Sleep between geocoding requests only when both inputs need geocoding
	if geocode.NeedsGeocode(p.origin) && geocode.NeedsGeocode(p.dest) {
		time.Sleep(1 * time.Second)
	}

	// Stage 2: Resolve destination
	done = stageTimer(logger, "geocode-dest")
	destResult, err := geocode.Resolve(p.dest, "Destination")
	if err != nil {
		return fmt.Errorf("resolving destination: %w", err)
	}
	done("result", destResult.DisplayName)

	// Stage 3: Fetch routes from OSRM
	fmt.Fprintln(stderr, "Fetching routes...")
	done = stageTimer(logger, "fetch-routes")
	routes, err := route.FetchRoutes(originResult.ToCoord(), destResult.ToCoord())
	if err != nil {
		return fmt.Errorf("fetching routes: %w", err)
	}
	fmt.Fprintf(stderr, "Found %d route(s)\n", len(routes))
	totalPts := 0
	for _, r := range routes {
		totalPts += len(r.Points)
	}
	done("routes", len(routes), "total_points", totalPts)

	// Stage 4: Score all routes
	done = stageTimer(logger, "score-routes")
	route.ScoreAll(routes)
	done("routes", len(routes))

	// Stage 5: Check road quality (soft failure)
	allPoints := collectAllPoints(routes)
	south, west, north, east := quality.BoundingBox(allPoints, 0.01)
	done = stageTimer(logger, "fetch-ways")
	ways, err := quality.FetchWays(p.overpassURL, south, west, north, east)
	wayCount := len(ways)
	if err != nil {
		fmt.Fprintf(stderr, "WARNING: Overpass API unavailable; road quality filtering skipped: %v\n", err)
		ways = nil
		wayCount = 0
	}
	done("ways", wayCount)

	totalPts = 0
	for _, r := range routes {
		totalPts += len(r.Points)
	}
	done = stageTimer(logger, "apply-quality", "routes", len(routes), "ways", wayCount, "total_points", totalPts)
	quality.ApplyQuality(routes, ways)
	done()

	// Stage 6: Select route by twist factor
	done = stageTimer(logger, "select-route")
	selectedIdx := route.SelectRoute(routes, p.twist)
	done("selected_idx", selectedIdx)

	// Stage 7: Write GPX output
	done = stageTimer(logger, "write-gpx")
	selected := routes[selectedIdx]
	if err := gpx.WriteGPX(p.out, selected.Points, "twisty route"); err != nil {
		return fmt.Errorf("writing GPX: %w", err)
	}
	done("path", p.out)

	// Stage 8: Print summary
	printSummary(routes, selectedIdx, p.out, p.showAll)

	logger.Debug("pipeline done", "total_elapsed_ms", time.Since(pipelineStart).Milliseconds())
	return nil
}

func newRouteCmd() *cobra.Command {
	var (
		origin      string
		dest        string
		twist       float64
		out         string
		showAll     bool
		verbose     bool
		overpassURL string
	)
	cmd := &cobra.Command{
		Use:           "route",
		Short:         "Find a twisty route between two addresses",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return execRoute(execRouteParams{
				origin:      origin,
				dest:        dest,
				twist:       twist,
				out:         out,
				showAll:     showAll,
				verbose:     verbose,
				overpassURL: overpassURL,
				stderr:      cmd.ErrOrStderr(),
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&origin, "origin", "", "Origin address or lat,lon")
	f.StringVar(&dest, "dest", "", "Destination address or lat,lon")
	f.Float64Var(&twist, "twist", 0.5, "0.0 = fastest, 1.0 = twistiest")
	f.StringVar(&out, "out", "route.gpx", "Output file path")
	f.BoolVar(&showAll, "show-all", false, "Print candidate comparison table")
	f.BoolVar(&verbose, "v", false, "Enable verbose timing logs to stderr")
	f.StringVar(&overpassURL, "overpass-url", quality.OverpassBaseURL, "Overpass API endpoint URL")
	return cmd
}
