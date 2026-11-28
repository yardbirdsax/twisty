package diag

import (
	"fmt"
	"math"
	"sort"

	"github.com/yardbirdsax/twisty/internal/geo"
	"github.com/yardbirdsax/twisty/internal/quality"
)

// FindCollections searches a slice of RoadCollections for entries whose Name
// matches the given name exactly. Useful for finding a specific road's output
// after running SimulatePipelineFull.
func FindCollections(collections []quality.RoadCollection, name string) []quality.RoadCollection {
	var result []quality.RoadCollection
	for _, c := range collections {
		if c.Name == name {
			result = append(result, c)
		}
	}
	return result
}

// FindCollectionsContainingWay searches a slice of RoadCollections for entries
// that include segments from the given OSM way ID. This is useful for finding
// which output collection(s) a specific way ended up in, regardless of the
// collection's name.
func FindCollectionsContainingWay(collections []quality.RoadCollection, wayID int64) []quality.RoadCollection {
	var result []quality.RoadCollection
	for _, c := range collections {
		for _, id := range c.WayIDs {
			if id == wayID {
				result = append(result, c)
				break
			}
		}
	}
	return result
}

// CollectionPassesOutputFilter returns true if a RoadCollection passes the
// standard output filter (PenalizedScore >= minScore AND TotalLength >=
// MinRoadLengthM). When minScore is 0, any positive penalized score passes.
func CollectionPassesOutputFilter(c quality.RoadCollection, minScore float64) bool {
	return c.PenalizedScore >= minScore && c.TotalLength >= quality.MinRoadLengthM
}

// FormatCollectionSummary returns a human-readable one-line summary of a
// RoadCollection, including name, scores, length, highway types, and whether
// it passes the output filter.
func FormatCollectionSummary(c quality.RoadCollection, minScore float64) string {
	passes := CollectionPassesOutputFilter(c, minScore)
	passStr := "PASS"
	if !passes {
		passStr = "FAIL"
	}
	return fmt.Sprintf("[%s] %s (sub=%d): score=%.1f penalized=%.1f (factor=%.2f) length=%.0f m (%.2f km) scorePerKm=%.1f types=%v ways=%d",
		passStr,
		c.Name, c.SubIndex,
		c.TotalScore, c.PenalizedScore, c.HighwayPenaltyFactor,
		c.TotalLength, c.TotalLength/1000,
		c.PenalizedPerKm,
		c.HighwayTypes,
		len(c.WayIDs),
	)
}

// ---------------------------------------------------------------------------
// Way-level tile lookup and collection-to-KML comparison
// ---------------------------------------------------------------------------

// CompareCollectionsToKML compares a pipeline simulation's output collections
// against a set of known KML way IDs (extracted from a KML file). Returns
// information about which simulation collections have ways that are present or
// absent in the KML output.
type CollectionComparison struct {
	// Collection is the simulated RoadCollection.
	Collection quality.RoadCollection

	// WaysInKML lists way IDs from this collection that appear in the KML.
	WaysInKML []int64

	// WaysMissing lists way IDs from this collection that do NOT appear in the KML.
	WaysMissing []int64

	// InKML is true if at least one way from this collection is in the KML.
	InKML bool

	// PassesFilter is true if this collection passes the output filter.
	PassesFilter bool
}

// CompareCollectionsToKMLWays compares simulated collections for a given road
// name against the set of way IDs found in the KML output. kmlWayIDs should
// contain all way IDs present anywhere in the KML for this road name.
func CompareCollectionsToKMLWays(collections []quality.RoadCollection, kmlWayIDs []int64, minScore float64) []CollectionComparison {
	kmlSet := make(map[int64]bool, len(kmlWayIDs))
	for _, id := range kmlWayIDs {
		kmlSet[id] = true
	}

	var results []CollectionComparison
	for _, c := range collections {
		comp := CollectionComparison{
			Collection:   c,
			PassesFilter: CollectionPassesOutputFilter(c, minScore),
		}
		for _, id := range c.WayIDs {
			if kmlSet[id] {
				comp.WaysInKML = append(comp.WaysInKML, id)
				comp.InKML = true
			} else {
				comp.WaysMissing = append(comp.WaysMissing, id)
			}
		}
		results = append(results, comp)
	}
	return results
}

// SortCollectionsByScore sorts a slice of RoadCollections by PenalizedScore
// descending. Returns a new sorted slice.
func SortCollectionsByScore(collections []quality.RoadCollection) []quality.RoadCollection {
	sorted := make([]quality.RoadCollection, len(collections))
	copy(sorted, collections)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].PenalizedScore > sorted[j].PenalizedScore
	})
	return sorted
}

// ---------------------------------------------------------------------------
// KML parsing and collection spacing analysis
// ---------------------------------------------------------------------------

// CollectionGap measures the distance between two KML road entries'
// nearest endpoints.
type CollectionGap struct {
	FromName  string
	FromCoord geo.Coord
	ToName    string
	ToCoord   geo.Coord
	DistanceM float64
}

// AnalyzeCollectionSpacing computes the minimum endpoint distance between
// every pair of KML road entries. This answers the question "how far apart
// are these collections?" Returns gaps sorted by distance ascending.
func AnalyzeCollectionSpacing(entries []KMLRoadEntry) []CollectionGap {
	var gaps []CollectionGap
	for i := 0; i < len(entries); i++ {
		for j := i + 1; j < len(entries); j++ {
			a, b := entries[i], entries[j]
			// Check all four endpoint pairs.
			type pair struct {
				from, to geo.Coord
			}
			pairs := []pair{
				{a.StartCoord, b.StartCoord},
				{a.StartCoord, b.EndCoord},
				{a.EndCoord, b.StartCoord},
				{a.EndCoord, b.EndCoord},
			}
			bestDist := math.MaxFloat64
			var bestPair pair
			for _, p := range pairs {
				d := geo.Haversine(p.from, p.to)
				if d < bestDist {
					bestDist = d
					bestPair = p
				}
			}
			gaps = append(gaps, CollectionGap{
				FromName:  a.Name,
				FromCoord: bestPair.from,
				ToName:    b.Name,
				ToCoord:   bestPair.to,
				DistanceM: bestDist,
			})
		}
	}

	sort.Slice(gaps, func(i, j int) bool {
		return gaps[i].DistanceM < gaps[j].DistanceM
	})
	return gaps
}

// ---------------------------------------------------------------------------
// Raw way KML rendering
// ---------------------------------------------------------------------------
