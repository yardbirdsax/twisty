package cli

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"
	"github.com/yardbirdsax/twisty/internal/geo"
	"github.com/yardbirdsax/twisty/internal/geocode"
	"github.com/yardbirdsax/twisty/internal/gpx"
	"github.com/yardbirdsax/twisty/internal/progress"
	"github.com/yardbirdsax/twisty/internal/quality"
	"github.com/yardbirdsax/twisty/internal/route"
	"github.com/yardbirdsax/twisty/internal/waypoint"
)

// ─── execRandom ───────────────────────────────────────────────────────────────

type execRandomParams struct {
	start       string
	timeDur     time.Duration
	avgSpeed    float64
	nWaypoints  int
	minUnder    int
	maxOver     int
	radiusStep  float64
	maxAttempts int
	out         string
	verbose     bool
	overpassURL string
	cacheDir    string
	tileSize    float64
	noCache     bool
	valhallaURL string
	stdout      io.Writer
	stderr      io.Writer
}

func execRandom(p execRandomParams) error {
	if p.stdout == nil {
		p.stdout = os.Stdout
	}
	stderr := p.stderr
	if stderr == nil {
		stderr = os.Stderr
	}

	if p.start == "" || p.timeDur == 0 {
		return fmt.Errorf("-start and -time are required")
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

	cacheDir := p.cacheDir
	if cacheDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return fmt.Errorf("cannot determine home directory: %w", err)
		}
		cacheDir = filepath.Join(home, ".twisty", "cache", "overpass")
	}
	scoreCacheDir := filepath.Join(filepath.Dir(cacheDir), "scores")

	tileCache := &quality.TileCache{Dir: cacheDir, Precision: 3}
	scoreCache := &quality.ScoreCache{Dir: scoreCacheDir, Precision: 3}
	if err := scoreCache.EnsureDir(); err != nil {
		return fmt.Errorf("creating score cache dir: %w", err)
	}

	ctx := context.Background()

	// Geocode the start point.
	startResult, err := geocode.Resolve(p.start, "Start")
	if err != nil {
		return fmt.Errorf("geocode: %w", err)
	}
	printResolution(p.stdout, p.start, "Start", startResult)
	startCoord := startResult.ToCoord()

	// Derive the search radius.
	timeHours := p.timeDur.Hours()
	radiusKm := waypoint.DeriveRadius(timeHours, p.avgSpeed)
	if p.verbose {
		fmt.Fprintf(stderr, "Derived radius: %.1f km\n", radiusKm)
	}

	// Fetch tiles for the initial radius, then score and aggregate.
	var fetchProgress quality.ProgressReporter = quality.NoopProgressReporter{}
	if !p.verbose && progress.IsTerminal(os.Stderr) {
		fetchProgress = progress.NewTileBar(os.Stderr, "Fetching tiles:")
	}
	cfg := quality.TileFetchConfig{
		Endpoint: p.overpassURL,
		TileSize: p.tileSize,
		Cache:    tileCache,
		NoCache:  p.noCache,
		Logger:   logger,
		Progress: fetchProgress,
	}

	if _, err := quality.FetchTiledWays(ctx, startCoord.Lat, startCoord.Lon, radiusKm, cfg); err != nil {
		return fmt.Errorf("fetch: %w", err)
	}
	tiles := quality.ComputeTiles(startCoord.Lat, startCoord.Lon, radiusKm, p.tileSize)
	var scoreProgress quality.ProgressReporter = quality.NoopProgressReporter{}
	if !p.verbose && progress.IsTerminal(os.Stderr) {
		scoreProgress = progress.NewTileBar(os.Stderr, "Scoring tiles:")
	}
	collections, _, err := scoreAndAggregateTiles(ctx, tiles, tileCache, scoreCache, p.noCache, logger, scoreProgress)
	if err != nil {
		return fmt.Errorf("score: %w", err)
	}

	// Compute tolerance window.
	targetSec := p.timeDur.Seconds()
	minSec := targetSec - float64(p.minUnder)*60
	maxSec := targetSec + float64(p.maxOver)*60

	// Initialize retry state.
	type attemptResult struct {
		r         route.Route
		waypoints []geo.Coord
		radius    float64
	}

	selector := &waypoint.ChainSelector{
		Start:         startCoord,
		ArcWidth:      120.0,
		AvgSpeedMPH:   p.avgSpeed,
		TimeBudgetSec: targetSec,
	}

	currentRadius := radiusKm
	scoredCollections := collections
	fetchedTiles := quality.ComputeTiles(startCoord.Lat, startCoord.Lon, radiusKm, p.tileSize)
	var bestResult *attemptResult
	lastDirection := ""

	for attempt := 1; attempt <= p.maxAttempts; attempt++ {
		r, wps, err := randomAttempt(scoredCollections, p.nWaypoints, startCoord, currentRadius, selector, p.valhallaURL)
		if err != nil {
			return fmt.Errorf("attempt %d: %w", attempt, err)
		}

		// Track best result.
		if bestResult == nil || math.Abs(r.Duration-targetSec) < math.Abs(bestResult.r.Duration-targetSec) {
			bestResult = &attemptResult{r: r, waypoints: wps, radius: currentRadius}
		}

		// Check tolerance window.
		if r.Duration >= minSec && r.Duration <= maxSec {
			bestResult = &attemptResult{r: r, waypoints: wps, radius: currentRadius}
			break
		}

		if attempt == p.maxAttempts {
			fmt.Fprintf(stderr,
				"Warning: max attempts (%d) reached; using closest result (actual %s)\n",
				p.maxAttempts, formatDuration(bestResult.r.Duration))
			break
		}

		// Determine adjustment direction.
		var direction string
		if r.Duration < minSec {
			direction = "expand"
		} else {
			direction = "contract"
		}

		// Oscillation detection.
		if lastDirection != "" && direction != lastDirection {
			fmt.Fprintf(stderr, "Oscillation detected; accepting best result (%s)\n",
				formatDuration(bestResult.r.Duration))
			break
		}
		lastDirection = direction

		if direction == "expand" {
			newRadius := currentRadius * (1 + p.radiusStep)
			fmt.Fprintf(stderr,
				"Attempt %d: route too short (%s), expanding radius to %.1fkm...\n",
				attempt+1, formatDuration(r.Duration), newRadius)

			// Fetch only the new outer annular ring.
			newTiles := quality.ComputeTiles(startCoord.Lat, startCoord.Lon, newRadius, p.tileSize)
			outerTiles := tileSetDifference(newTiles, fetchedTiles)

			if len(outerTiles) > 0 {
				var expandFetchProgress quality.ProgressReporter = quality.NoopProgressReporter{}
				if !p.verbose && progress.IsTerminal(os.Stderr) {
					expandFetchProgress = progress.NewTileBar(os.Stderr, "Expanding fetch:")
				}
				outerCfg := quality.TileFetchConfig{
					Endpoint: p.overpassURL,
					TileSize: p.tileSize,
					Cache:    tileCache,
					NoCache:  p.noCache,
					Logger:   logger,
					Progress: expandFetchProgress,
				}
				if _, err := quality.FetchTiledWaysForTiles(ctx, outerTiles, outerCfg); err != nil {
					return fmt.Errorf("expand fetch: %w", err)
				}
				var expandScoreProgress quality.ProgressReporter = quality.NoopProgressReporter{}
				if !p.verbose && progress.IsTerminal(os.Stderr) {
					expandScoreProgress = progress.NewTileBar(os.Stderr, "Expanding score:")
				}
				outerCollections, _, err := scoreAndAggregateTiles(ctx, outerTiles, tileCache, scoreCache, p.noCache, logger, expandScoreProgress)
				if err != nil {
					return fmt.Errorf("expand score: %w", err)
				}
				scoredCollections = append(scoredCollections, outerCollections...)
			}

			fetchedTiles = newTiles
			currentRadius = newRadius

		} else { // contract
			newRadius := currentRadius * (1 - p.radiusStep)
			fmt.Fprintf(stderr,
				"Attempt %d: route too long (%s), contracting radius to %.1fkm...\n",
				attempt+1, formatDuration(r.Duration), newRadius)
			// No tile work needed. Just tighten the effective radius.
			currentRadius = newRadius
		}
	}

	// Write GPX and print summary using best result.
	gpxWaypoints := make([]gpx.Waypoint, 0, len(bestResult.r.Maneuvers))
	for _, m := range bestResult.r.Maneuvers {
		name := m.Instruction
		if len(name) > 40 {
			name = name[:40]
		}
		desc := m.Instruction + " — " + formatDuration(m.TimeSec) + ", " + fmt.Sprintf("%.2fkm", m.LengthKm)
		gpxWaypoints = append(gpxWaypoints, gpx.Waypoint{
			Lat:  m.Location.Lat,
			Lon:  m.Location.Lon,
			Name: name,
			Desc: desc,
		})
	}
	if err := gpx.WriteGPXWithWaypoints(p.out, bestResult.r.Points, gpxWaypoints, "twisty random"); err != nil {
		return fmt.Errorf("write GPX: %w", err)
	}

	// Write waypoints GPX showing what we sent to Valhalla.
	if len(bestResult.waypoints) > 0 {
		wpGPX := make([]gpx.Waypoint, len(bestResult.waypoints))
		for i, wp := range bestResult.waypoints {
			wpGPX[i] = gpx.Waypoint{
				Lat:  wp.Lat,
				Lon:  wp.Lon,
				Name: fmt.Sprintf("WP%d", i+1),
			}
		}
		if err := gpx.WriteGPXWithWaypoints("random_waypoints.gpx", bestResult.waypoints, wpGPX, "waypoints"); err != nil {
			return fmt.Errorf("write waypoints GPX: %w", err)
		}
		fmt.Fprintf(stderr, "Waypoints GPX written to random_waypoints.gpx (%d waypoints)\n", len(bestResult.waypoints))
	}

	distKm := bestResult.r.Distance / 1000
	fmt.Fprintf(stderr, "Route: distance=%.1fkm  duration=%s  angular=%.1f/km  score=%.1f  points=%d\n",
		distKm,
		formatDuration(bestResult.r.Duration),
		bestResult.r.Stats.AngularDensity,
		bestResult.r.Stats.AdjustedScore,
		len(bestResult.r.Points),
	)
	fmt.Fprintf(stderr, "GPX written to %s\n", p.out)
	return nil
}

func newRandomCmd() *cobra.Command {
	var (
		start       string
		timeDur     time.Duration
		avgSpeed    float64
		nWaypoints  int
		minUnder    int
		maxOver     int
		radiusStep  float64
		maxAttempts int
		out         string
		verbose     bool
		overpassURL string
		cacheDir    string
		tileSize    float64
		noCache     bool
		valhallaURL string
	)
	cmd := &cobra.Command{
		Use:           "random",
		Short:         "Generate a random twisty loop route",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return execRandom(execRandomParams{
				start:       start,
				timeDur:     timeDur,
				avgSpeed:    avgSpeed,
				nWaypoints:  nWaypoints,
				minUnder:    minUnder,
				maxOver:     maxOver,
				radiusStep:  radiusStep,
				maxAttempts: maxAttempts,
				out:         out,
				verbose:     verbose,
				overpassURL: overpassURL,
				cacheDir:    cacheDir,
				tileSize:    tileSize,
				noCache:     noCache,
				valhallaURL: valhallaURL,
				stdout:      cmd.OutOrStdout(),
				stderr:      cmd.ErrOrStderr(),
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&start, "start", "", "start/end address or lat,lon (required)")
	f.DurationVar(&timeDur, "time", 0, "target ride duration, e.g. 2h (required)")
	f.Float64Var(&avgSpeed, "avg-speed", waypoint.DefaultAvgSpeedMPH, "average speed in mph")
	f.IntVar(&nWaypoints, "waypoints", 5, "number of intermediate waypoints")
	f.IntVar(&minUnder, "min-under", 15, "acceptable shortfall in minutes")
	f.IntVar(&maxOver, "max-over", 5, "acceptable overage in minutes")
	f.Float64Var(&radiusStep, "radius-step", 0.25, "radius adjustment factor per retry (0 < x < 1)")
	f.IntVar(&maxAttempts, "max-attempts", 3, "maximum Valhalla calls before accepting best result")
	f.StringVar(&out, "out", "random_loop.gpx", "output GPX file path")
	f.BoolVar(&verbose, "v", false, "verbose output")
	f.StringVar(&overpassURL, "overpass-url", quality.OverpassBaseURL, "Overpass API URL")
	f.StringVar(&cacheDir, "cache-dir", "", "tile cache directory (default: ~/.twisty/cache/overpass/)")
	f.Float64Var(&tileSize, "tile-size", 0.1, "tile size in degrees")
	f.BoolVar(&noCache, "no-cache", false, "disable tile and score cache reads")
	f.StringVar(&valhallaURL, "valhalla-url", "https://valhalla1.openstreetmap.de", "Valhalla routing API URL")
	return cmd
}
