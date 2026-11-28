package cli

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/spf13/cobra"
	"github.com/yardbirdsax/twisty/internal/geocode"
	"github.com/yardbirdsax/twisty/internal/progress"
	"github.com/yardbirdsax/twisty/internal/quality"
)

// ─── execScore ───────────────────────────────────────────────────────────────

type execScoreParams struct {
	address         string
	radius          float64
	tileSize        float64
	cacheDir        string
	noCache         bool
	clearCache      bool
	clearScoreCache bool
	verbose         bool
	outPath         string
	minScore        float64
	minSpeed        float64
	multiColor      bool
	overpassURL     string
	fetchDelay      string
	stderr          io.Writer
}

func execScore(p execScoreParams) error {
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

	if p.address == "" {
		return fmt.Errorf("-address is required")
	}

	if p.outPath == "" {
		return fmt.Errorf("-out is required")
	}

	if p.radius <= 0 {
		return fmt.Errorf("-radius must be > 0 km")
	}

	if p.tileSize <= 0 {
		return fmt.Errorf("-tile-size must be greater than 0")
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

	tileCache := &quality.TileCache{
		Dir:       cacheDir,
		Precision: 3,
	}
	scoreCache := &quality.ScoreCache{
		Dir:       scoreCacheDir,
		Precision: 3,
	}

	if err := scoreCache.EnsureDir(); err != nil {
		return fmt.Errorf("creating score cache dir: %w", err)
	}

	if p.clearCache {
		logger.Info("clearing tile cache", "dir", cacheDir)
		if err := tileCache.ClearAll(); err != nil {
			return fmt.Errorf("clearing tile cache: %w", err)
		}
		fmt.Fprintln(stderr, "Tile cache cleared.")

		logger.Info("clearing score cache", "dir", scoreCacheDir)
		if err := scoreCache.ClearAll(); err != nil {
			return fmt.Errorf("clearing score cache: %w", err)
		}
		fmt.Fprintln(stderr, "Score cache cleared.")
	}

	if p.clearScoreCache {
		logger.Info("clearing score cache", "dir", scoreCacheDir)
		if err := scoreCache.ClearAll(); err != nil {
			return fmt.Errorf("clearing score cache: %w", err)
		}
		fmt.Fprintln(stderr, "Score cache cleared.")
	}

	// Geocode the address.
	centerResult, err := geocode.Resolve(p.address, "Center")
	if err != nil {
		return fmt.Errorf("resolving address: %w", err)
	}
	logger.Debug("geocoded address", "display_name", centerResult.DisplayName)

	// Fetch any missing tiles before scoring.
	var fetchProgress quality.ProgressReporter = quality.NoopProgressReporter{}
	if !p.verbose && progress.IsTerminal(os.Stderr) {
		fetchProgress = progress.NewTileBar(os.Stderr, "Fetching tiles:")
	}
	fetchCfg := quality.TileFetchConfig{
		Endpoint: p.overpassURL,
		TileSize: p.tileSize,
		Cache:    tileCache,
		Logger:   logger,
		Progress: fetchProgress,
	}
	if p.fetchDelay != "" {
		d, err := time.ParseDuration(p.fetchDelay)
		if err != nil {
			return fmt.Errorf("invalid -fetch-delay %q: %w", p.fetchDelay, err)
		}
		fetchCfg.RateLimitDelay = d
	}
	if _, err := quality.FetchTiledWays(context.Background(), centerResult.Lat, centerResult.Lon, p.radius, fetchCfg); err != nil {
		return fmt.Errorf("fetching tiles: %w", err)
	}

	// Compute tiles.
	tiles := quality.ComputeTiles(centerResult.Lat, centerResult.Lon, p.radius, p.tileSize)
	logger.Debug("computed tiles", "count", len(tiles))

	totalTiles := len(tiles)

	// Phase A + B: concurrent tile scoring, name-group aggregation, and penalties.
	var scoreProgress quality.ProgressReporter = quality.NoopProgressReporter{}
	if !p.verbose && progress.IsTerminal(os.Stderr) {
		scoreProgress = progress.NewTileBar(os.Stderr, "Scoring tiles:")
	}
	collections, stats, err := scoreAndAggregateTiles(
		context.Background(),
		tiles,
		tileCache,
		scoreCache,
		p.noCache,
		logger,
		scoreProgress,
	)
	if err != nil {
		return fmt.Errorf("processing tiles: %w", err)
	}

	if len(collections) == 0 {
		fmt.Fprintln(stderr, "WARNING: No road data found for this area. Writing empty KML.")
		f, err := os.Create(p.outPath)
		if err != nil {
			return fmt.Errorf("creating output file: %w", err)
		}
		defer f.Close()
		if p.multiColor {
			return quality.WriteKML(f, nil, p.minScore, p.minSpeed)
		}
		return quality.WriteKMLSingleColor(f, nil, p.minScore, p.minSpeed)
	}

	fmt.Fprintln(stderr, "Score complete.")
	fmt.Fprintf(stderr, "  Tiles processed: %d\n", totalTiles)
	fmt.Fprintf(stderr, "  Cache hits:       %d\n", stats.cacheHits.Load())
	fmt.Fprintf(stderr, "  Ways scored:      %d\n", stats.totalWays.Load())
	fmt.Fprintf(stderr, "  Segments scored:  %d\n", stats.totalSegs.Load())

	// Stage 7: KML Output
	f, err := os.Create(p.outPath)
	if err != nil {
		return fmt.Errorf("creating output file: %w", err)
	}
	defer f.Close()

	if p.multiColor {
		if err := quality.WriteKML(f, collections, p.minScore, p.minSpeed); err != nil {
			return fmt.Errorf("writing KML: %w", err)
		}
	} else {
		if err := quality.WriteKMLSingleColor(f, collections, p.minScore, p.minSpeed); err != nil {
			return fmt.Errorf("writing KML: %w", err)
		}
	}

	// Count collections that pass the min-score, min-length, and min-speed filters.
	inOutput := 0
	for _, c := range collections {
		if c.PenalizedScore < p.minScore || c.TotalLength < quality.MinRoadLengthM {
			continue
		}
		if p.minSpeed > 0 && quality.SpeedPassingFraction(c.WaySpeeds, c.TotalLength, p.minSpeed) < 0.5 {
			continue
		}
		inOutput++
	}

	if inOutput == 0 {
		fmt.Fprintf(stderr, "WARNING: No road collections passed the output filters. KML output is empty.\n")
	}

	filterDesc := fmt.Sprintf("min-score %.0f, min-length %.0f m", p.minScore, quality.MinRoadLengthM)
	if p.minSpeed > 0 {
		filterDesc += fmt.Sprintf(", min-speed %.0f mph", p.minSpeed)
	}
	fmt.Fprintf(stderr, "Aggregated %d road collections (%d in output after %s filters).\n", len(collections), inOutput, filterDesc)

	// Top 5 roads by penalized score (sorted descending)
	topN := min(5, len(collections))

	// Sort a copy for summary output
	sorted := make([]quality.RoadCollection, len(collections))
	copy(sorted, collections)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].PenalizedScore > sorted[j].PenalizedScore
	})

	if topN > 0 {
		fmt.Fprintln(stderr, "Top roads:")
		for i := range topN {
			fmt.Fprintf(stderr, "  %d. %-20s — %d\n", i+1, sorted[i].DisplayName(), int(sorted[i].PenalizedScore))
		}
	}

	fmt.Fprintf(stderr, "Output: %s\n", p.outPath)
	return nil
}

func newScoreCmd() *cobra.Command {
	var (
		address         string
		radius          float64
		tileSize        float64
		cacheDir        string
		noCache         bool
		clearCache      bool
		clearScoreCache bool
		verbose         bool
		outPath         string
		minScore        float64
		minSpeed        float64
		multiColor      bool
		overpassURL     string
		fetchDelay      string
	)
	cmd := &cobra.Command{
		Use:           "score",
		Short:         "Score road twistiness in a radius and output KML",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return execScore(execScoreParams{
				address:         address,
				radius:          radius,
				tileSize:        tileSize,
				cacheDir:        cacheDir,
				noCache:         noCache,
				clearCache:      clearCache,
				clearScoreCache: clearScoreCache,
				verbose:         verbose,
				outPath:         outPath,
				minScore:        minScore,
				minSpeed:        minSpeed,
				multiColor:      multiColor,
				overpassURL:     overpassURL,
				fetchDelay:      fetchDelay,
				stderr:          cmd.ErrOrStderr(),
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&address, "address", "", "Location center address (required)")
	f.Float64Var(&radius, "radius", 25.0, "Search radius in km")
	f.Float64Var(&tileSize, "tile-size", 0.1, "Tile size in degrees")
	f.StringVar(&cacheDir, "cache-dir", "", "Overpass tile cache directory (default: ~/.twisty/cache/overpass/)")
	f.BoolVar(&noCache, "no-cache", false, "Skip score cache reads (still writes)")
	f.BoolVar(&clearCache, "clear-cache", false, "Delete all cached tiles and score cache entries before running")
	f.BoolVar(&clearScoreCache, "clear-score-cache", false, "Delete all score cache entries before running")
	f.BoolVar(&verbose, "v", false, "Enable verbose logging to stderr")
	f.StringVar(&outPath, "out", "", "Output KML file path (required)")
	f.Float64Var(&minScore, "min-score", 0, "Minimum penalized score to include in output")
	f.Float64Var(&minSpeed, "min-speed", 0, "Minimum speed limit in mph; exclude roads where majority of length is below this")
	f.BoolVar(&multiColor, "multi-color", false, "Use per-segment tier coloring instead of single-color per-road")
	f.StringVar(&overpassURL, "overpass-url", quality.OverpassBaseURL, "Overpass API endpoint URL")
	f.StringVar(&fetchDelay, "fetch-delay", "", "delay between tile fetches in Go duration format (e.g. 500ms, 2s); default 1s")
	return cmd
}
