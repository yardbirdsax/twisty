package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/yardbirdsax/twisty/internal/geo"
	"github.com/yardbirdsax/twisty/internal/quality"
	"github.com/yardbirdsax/twisty/internal/route"
	"github.com/yardbirdsax/twisty/internal/update"
	"github.com/yardbirdsax/twisty/internal/waypoint"
)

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

// refuseDuringUpdate is a cobra PreRunE for commands that must not run while
// `twisty update` is swapping data underneath them.
func refuseDuringUpdate(cmd *cobra.Command, args []string) error {
	if pid, held := update.UpdateRunning(); held {
		return fmt.Errorf("twisty update is running (pid %d); wait for it to finish before running `%s`", pid, cmd.CommandPath())
	}
	return nil
}
