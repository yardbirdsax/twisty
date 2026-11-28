package cli

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"
	"github.com/yardbirdsax/twisty/internal/geocode"
	"github.com/yardbirdsax/twisty/internal/progress"
	"github.com/yardbirdsax/twisty/internal/quality"
)

// ─── execFetch ────────────────────────────────────────────────────────────────

type execFetchParams struct {
	address        string
	radius         float64
	tileSize       float64
	cacheDir       string
	noCache        bool
	clearCache     bool
	purgeOlderThan string
	verbose        bool
	overpassURL    string
	fetchDelay     string
	stderr         io.Writer
}

func execFetch(p execFetchParams) error {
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

	if p.address == "" {
		return fmt.Errorf("--address is required")
	}

	if p.radius <= 0 {
		return fmt.Errorf("--radius must be greater than 0")
	}

	if p.tileSize <= 0 {
		return fmt.Errorf("--tile-size must be greater than 0")
	}

	cacheDir := p.cacheDir
	if cacheDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return fmt.Errorf("cannot determine home directory: %w", err)
		}
		cacheDir = filepath.Join(home, ".twisty", "cache", "overpass")
	}

	cache := &quality.TileCache{
		Dir:       cacheDir,
		Precision: 3,
	}

	// Handle --clear-cache
	if p.clearCache {
		logger.Info("clearing cache", "dir", cacheDir)
		if err := cache.ClearAll(); err != nil {
			return fmt.Errorf("clearing cache: %w", err)
		}
		fmt.Fprintln(stderr, "Cache cleared.")
	}

	// Handle --purge-older-than
	if p.purgeOlderThan != "" {
		dur, err := parseDuration(p.purgeOlderThan)
		if err != nil {
			return fmt.Errorf("parsing --purge-older-than: %w", err)
		}
		count, err := cache.PurgeOlderThan(dur)
		if err != nil {
			return fmt.Errorf("purging cache: %w", err)
		}
		logger.Info("purged old cache files", "count", count, "older_than", p.purgeOlderThan)
		fmt.Fprintf(stderr, "Purged %d old cache file(s).\n", count)
	}

	// Geocode the address
	logger.Info("pipeline start", "mode", "tiled-fetch", "address", p.address)
	done := stageTimer(logger, "geocode-center")
	centerResult, err := geocode.Resolve(p.address, "Center")
	if err != nil {
		return fmt.Errorf("resolving address: %w", err)
	}
	done("result", centerResult.DisplayName)

	// Run tiled fetch
	var tileProgress quality.ProgressReporter = quality.NoopProgressReporter{}
	if !p.verbose && progress.IsTerminal(os.Stderr) {
		tileProgress = progress.NewTileBar(os.Stderr, "Fetching tiles:")
	}

	cfg := quality.TileFetchConfig{
		Endpoint: p.overpassURL,
		TileSize: p.tileSize,
		Cache:    cache,
		NoCache:  p.noCache,
		Logger:   logger,
		Progress: tileProgress,
	}
	if p.fetchDelay != "" {
		d, err := time.ParseDuration(p.fetchDelay)
		if err != nil {
			return fmt.Errorf("invalid -fetch-delay %q: %w", p.fetchDelay, err)
		}
		cfg.RateLimitDelay = d
	}

	done = stageTimer(logger, "fetch-tiled-ways")
	ways, err := quality.FetchTiledWays(context.Background(), centerResult.Lat, centerResult.Lon, p.radius, cfg)
	if err != nil {
		return fmt.Errorf("fetching tiled ways: %w", err)
	}
	done("ways", len(ways))

	fmt.Fprintf(stderr, "Tiled fetch complete: %d deduplicated ways found.\n", len(ways))
	logger.Debug("pipeline done", "total_elapsed_ms", time.Since(pipelineStart).Milliseconds())
	return nil
}

func newFetchCmd() *cobra.Command {
	var (
		address        string
		radius         float64
		tileSize       float64
		cacheDir       string
		noCache        bool
		clearCache     bool
		purgeOlderThan string
		verbose        bool
		overpassURL    string
		fetchDelay     string
	)
	cmd := &cobra.Command{
		Use:           "fetch",
		Short:         "Fetch and cache Overpass tile data for a region",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return execFetch(execFetchParams{
				address:        address,
				radius:         radius,
				tileSize:       tileSize,
				cacheDir:       cacheDir,
				noCache:        noCache,
				clearCache:     clearCache,
				purgeOlderThan: purgeOlderThan,
				verbose:        verbose,
				overpassURL:    overpassURL,
				fetchDelay:     fetchDelay,
				stderr:         cmd.ErrOrStderr(),
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&address, "address", "", "Address for curvature pipeline center point")
	f.Float64Var(&radius, "radius", 25.0, "Search radius in km (max 50)")
	f.Float64Var(&tileSize, "tile-size", 0.1, "Tile size in degrees")
	f.StringVar(&cacheDir, "cache-dir", "", "Overpass tile cache directory (default: ~/.twisty/cache/overpass/)")
	f.BoolVar(&noCache, "no-cache", false, "Bypass cache reads (still writes)")
	f.BoolVar(&clearCache, "clear-cache", false, "Delete all cached tiles before fetching")
	f.StringVar(&purgeOlderThan, "purge-older-than", "", "Purge cache files older than duration (e.g., 90d, 6m where m=months not minutes)")
	f.BoolVar(&verbose, "v", false, "Enable verbose timing logs to stderr")
	f.StringVar(&overpassURL, "overpass-url", quality.OverpassBaseURL, "Overpass API endpoint URL")
	f.StringVar(&fetchDelay, "fetch-delay", "", "delay between tile fetches in Go duration format (e.g. 500ms, 2s); default 1s")
	return cmd
}
