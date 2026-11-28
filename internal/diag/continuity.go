package diag

import (
	"math"

	"github.com/yardbirdsax/twisty/internal/geo"
	"github.com/yardbirdsax/twisty/internal/quality"
)

// WayEndpoint represents one end of a way (first or last geometry node).
type WayEndpoint struct {
	WayID int64
	Coord geo.Coord
	IsEnd bool // false = start, true = end
}

// WayGap represents a gap between two way endpoints that exceeds the
// connectivity threshold.
type WayGap struct {
	FromWayID int64
	FromCoord geo.Coord
	ToWayID   int64
	ToCoord   geo.Coord
	DistanceM float64
}

// ContinuityResult holds the analysis of whether a set of ways forms a
// contiguous path.
type ContinuityResult struct {
	TotalWays      int
	TotalNodes     int
	Components     int      // number of connected components
	ComponentSizes []int    // way count per component
	Gaps           []WayGap // gaps between closest unconnected endpoints
	IsContiguous   bool     // true if all ways form a single connected chain
	OverallBBox    BBox     // bounding box of all ways
	TotalLengthM   float64  // sum of haversine distances across all way geometry
}

// AnalyzeWayContinuity checks whether a set of ways form a contiguous path.
// It uses the same connected-component logic as the pipeline (endpoint
// proximity), then identifies gaps between components.
func AnalyzeWayContinuity(ways []quality.Way, proximityM float64) ContinuityResult {
	result := ContinuityResult{
		TotalWays: len(ways),
	}
	if len(ways) == 0 {
		return result
	}

	// Collect all geometry coordinates for bounding box, and compute total length.
	var allCoords []geo.Coord
	for _, w := range ways {
		result.TotalNodes += len(w.Geometry)
		allCoords = append(allCoords, w.Geometry...)
		for i := 0; i < len(w.Geometry)-1; i++ {
			result.TotalLengthM += geo.Haversine(w.Geometry[i], w.Geometry[i+1])
		}
	}
	result.OverallBBox = BBoxForCoords(allCoords, 0)

	// Score the ways so we can use FindConnectedComponents (which works on
	// ScoredWay). We only need the geometry endpoints.
	scored := make([]quality.ScoredWay, len(ways))
	for i, w := range ways {
		segs := make([]quality.ScoredSegment, 0)
		if len(w.Geometry) >= 2 {
			segs = append(segs, quality.ScoredSegment{
				Start: w.Geometry[0],
				End:   w.Geometry[len(w.Geometry)-1],
			})
		}
		scored[i] = quality.ScoredWay{
			WayID:    w.ID,
			Tags:     w.Tags,
			Segments: segs,
		}
	}

	components := quality.FindConnectedComponents(scored, proximityM)
	result.Components = len(components)
	result.IsContiguous = len(components) <= 1

	for _, comp := range components {
		result.ComponentSizes = append(result.ComponentSizes, len(comp))
	}

	// Find gaps between components: for each pair of components, find the
	// closest pair of endpoints.
	if len(components) > 1 {
		type compEndpoints struct {
			starts []WayEndpoint
			ends   []WayEndpoint
		}
		var compEps []compEndpoints
		for _, comp := range components {
			var ce compEndpoints
			for _, sw := range comp {
				if len(sw.Segments) > 0 {
					ce.starts = append(ce.starts, WayEndpoint{
						WayID: sw.WayID, Coord: sw.Segments[0].Start, IsEnd: false,
					})
					ce.ends = append(ce.ends, WayEndpoint{
						WayID: sw.WayID, Coord: sw.Segments[len(sw.Segments)-1].End, IsEnd: true,
					})
				}
			}
			compEps = append(compEps, ce)
		}

		// For each pair of components, find minimum gap.
		for i := 0; i < len(compEps); i++ {
			for j := i + 1; j < len(compEps); j++ {
				bestDist := math.MaxFloat64
				var bestGap WayGap
				allI := append(compEps[i].starts, compEps[i].ends...)
				allJ := append(compEps[j].starts, compEps[j].ends...)
				for _, ei := range allI {
					for _, ej := range allJ {
						d := geo.Haversine(ei.Coord, ej.Coord)
						if d < bestDist {
							bestDist = d
							bestGap = WayGap{
								FromWayID: ei.WayID,
								FromCoord: ei.Coord,
								ToWayID:   ej.WayID,
								ToCoord:   ej.Coord,
								DistanceM: d,
							}
						}
					}
				}
				result.Gaps = append(result.Gaps, bestGap)
			}
		}
	}

	return result
}

// OrderWaysByGeography sorts ways by their starting latitude (south to north),
// breaking ties by starting longitude (west to east). This produces a
// human-readable order for ways along a route.
func OrderWaysByGeography(ways []quality.Way) []quality.Way {
	sorted := make([]quality.Way, len(ways))
	copy(sorted, ways)
	for i := 1; i < len(sorted); i++ {
		for j := i; j > 0; j-- {
			a, b := sorted[j-1], sorted[j]
			aLat, aLon := wayStartCoord(a)
			bLat, bLon := wayStartCoord(b)
			if aLat > bLat || (aLat == bLat && aLon > bLon) {
				sorted[j-1], sorted[j] = sorted[j], sorted[j-1]
			}
		}
	}
	return sorted
}

func wayStartCoord(w quality.Way) (lat, lon float64) {
	if len(w.Geometry) == 0 {
		return 0, 0
	}
	return w.Geometry[0].Lat, w.Geometry[0].Lon
}

// ---------------------------------------------------------------------------
// Full-pipeline simulation and road-level collection search
// ---------------------------------------------------------------------------
