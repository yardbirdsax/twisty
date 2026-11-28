package cli

import (
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/yardbirdsax/twisty/internal/geo"
	"github.com/yardbirdsax/twisty/internal/update"
	"github.com/yardbirdsax/twisty/internal/quality"
	"github.com/yardbirdsax/twisty/internal/route"
	"github.com/yardbirdsax/twisty/internal/waypoint"
)

// ─── Shared helpers ───────────────────────────────────────────────────────────
// parseDuration parses a duration string supporting Nd (days), Nm (months),
// and standard Go durations (e.g., 24h).
func parseDuration(s string) (time.Duration, error) {
	if len(s) == 0 {
		return 0, fmt.Errorf("empty duration string")
	}

	suffix := s[len(s)-1]
	switch suffix {
	case 'd':
		prefix := s[:len(s)-1]
		n, err := strconv.Atoi(prefix)
		if err != nil {
			return 0, fmt.Errorf("invalid duration %q: prefix must be a positive integer", s)
		}
		if n <= 0 {
			return 0, fmt.Errorf("invalid duration %q: prefix must be a positive integer", s)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	case 'm':
		// Treat Nm as months (approximate: 1 month = 30 days).
		// e.g., "6m" → 180 days. Use Go duration parsing for other forms (e.g., "24h").
		// Note: "m" means months here, not minutes. Use "Nh" for hour-based durations.
		prefix := s[:len(s)-1]
		n, err := strconv.Atoi(prefix)
		if err != nil {
			return 0, fmt.Errorf("invalid duration %q: prefix must be a positive integer (note: 'm' means months, not minutes; use e.g. '24h' for Go durations)", s)
		}
		if n <= 0 {
			return 0, fmt.Errorf("invalid duration %q: prefix must be a positive integer", s)
		}
		return time.Duration(n) * 30 * 24 * time.Hour, nil
	default:
		// Try standard Go duration
		return time.ParseDuration(s)
	}
}

// stageTimer logs the start of a pipeline stage and returns a closure that logs
// the elapsed duration when called with optional extra key-value fields.
func stageTimer(logger *slog.Logger, stage string, fields ...any) func(...any) {
	start := time.Now()
	logger.Debug("stage start", append([]any{"stage", stage}, fields...)...)
	return func(extra ...any) {
		args := append([]any{"stage", stage, "elapsed_ms", time.Since(start).Milliseconds()}, extra...)
		logger.Debug("stage done", args...)
	}
}

// formatDuration formats seconds as "XhYm" or "Ym" if under one hour.
func formatDuration(secs float64) string {
	total := int(secs)
	h := total / 3600
	m := (total % 3600) / 60
	if h > 0 {
		return fmt.Sprintf("%dh%dm", h, m)
	}
	return fmt.Sprintf("%dm", m)
}

// randomAttempt runs waypoint selection and FetchLoopRouteFromURL for a single attempt.
// collections is the full scored set; effectiveRadius constrains the selector.
func randomAttempt(
	collections []quality.RoadCollection,
	nWaypoints int,
	start geo.Coord,
	effectiveRadius float64,
	selector waypoint.WaypointSelector,
	valhallaURL string,
) (route.Route, []geo.Coord, error) {
	wps := selector.Select(collections, nWaypoints, start, effectiveRadius)
	r, err := route.FetchLoopRouteFromURL(valhallaURL, start, wps)
	return r, wps, err
}

// tileSetDifference returns tiles in expanded that are not in existing.
func tileSetDifference(expanded, existing []quality.Tile) []quality.Tile {
	seen := make(map[string]bool, len(existing))
	for _, t := range existing {
		seen[tileKey(t)] = true
	}
	var result []quality.Tile
	for _, t := range expanded {
		if !seen[tileKey(t)] {
			result = append(result, t)
		}
	}
	return result
}

func tileKey(t quality.Tile) string {
	return fmt.Sprintf("%.6f,%.6f", t.South, t.West)
}

// collectAllPoints returns all route point slices for use with quality.BoundingBox.
func collectAllPoints(routes []route.Route) [][]geo.Coord {
	all := make([][]geo.Coord, len(routes))
	for i, r := range routes {
		all[i] = r.Points
	}
	return all
}

// printSummary prints the route comparison table (if showAll) and the selected route summary.
func printSummary(routes []route.Route, selectedIdx int, outPath string, showAll bool) {
	if showAll {
		fmt.Println("Route comparison:")
		fmt.Println("--------")
		fmt.Printf("%-8s %-12s %-10s %-16s %s\n", "Route", "Distance", "Duration", "Angular/km", "Twist Score")
		fmt.Println("--------")
		for i, r := range routes {
			distKm := r.Distance / 1000
			durMin := r.Duration / 60
			marker := ""
			if i == selectedIdx {
				marker = " *"
			}
			fmt.Printf("%-8d %-12.1f %-10.0f %-16.1f %.1f%s\n",
				i+1,
				distKm,
				durMin,
				r.Stats.AngularDensity,
				r.Stats.AdjustedScore,
				marker,
			)
		}
		fmt.Println("--------")
		fmt.Println("Distance in km, Duration in minutes")
		fmt.Println()
	}

	selected := routes[selectedIdx]
	distKm := selected.Distance / 1000
	durMin := selected.Duration / 60
	fmt.Printf("Selected route: distance=%.1fkm duration=%.0fmin angular=%.1f/km score=%.1f points=%d\n",
		distKm,
		durMin,
		selected.Stats.AngularDensity,
		selected.Stats.AdjustedScore,
		len(selected.Points),
	)
	fmt.Printf("GPX written to %s\n", outPath)
}

// refuseDuringUpdate is a cobra PreRunE for commands that must not run while
// `twisty update` is swapping data underneath them.
func refuseDuringUpdate(cmd *cobra.Command, args []string) error {
	if pid, held := update.UpdateRunning(); held {
		return fmt.Errorf("twisty update is running (pid %d); wait for it to finish before running `%s`", pid, cmd.CommandPath())
	}
	return nil
}
