package diag

import (
	"github.com/yardbirdsax/twisty/internal/geo"
	"github.com/yardbirdsax/twisty/internal/quality"
)

// PipelineResult holds the output of SimulatePipeline.
type PipelineResult struct {
	Grouped     map[string][]quality.ScoredWay
	Collections []quality.RoadCollection
}

// SimulatePipeline runs the full scoring pipeline on cached tile data for a
// given set of tiles. It is single-threaded and deterministic. Tiles with no
// cache data are silently skipped.
func SimulatePipeline(tiles []quality.Tile, cfg CacheConfig) (PipelineResult, error) {
	tc := cfg.tileCache()
	sc := cfg.scoreCache()

	// Phase A: load and score each tile, group by name+ref with WayID dedup.
	grouped := make(map[string][]quality.ScoredWay)
	seenPerGroup := make(map[string]map[int64]bool)

	for _, tile := range tiles {
		if !tc.Has(tile) {
			continue
		}
		rawData, err := tc.Read(tile)
		if err != nil {
			continue
		}

		var scoredWays []quality.ScoredWay
		if cached, hit := sc.Read(tile, rawData); hit {
			scoredWays = cached
		} else {
			ways, err := quality.ParseTileData(rawData)
			if err != nil {
				continue
			}
			result := quality.RunScorePipeline(ways)
			scoredWays = result.ScoredWays
		}

		for _, w := range scoredWays {
			for _, key := range quality.GroupKeys(w) {
				if seenPerGroup[key] == nil {
					seenPerGroup[key] = make(map[int64]bool)
				}
				if !seenPerGroup[key][w.WayID] {
					seenPerGroup[key][w.WayID] = true
					grouped[key] = append(grouped[key], w)
				}
			}
		}
	}

	// Phase B: aggregate each name group into road collections.
	var collections []quality.RoadCollection
	for name, ways := range grouped {
		cols := quality.AggregateNameGroup(name, ways)
		collections = append(collections, cols...)
	}

	quality.ApplyPenalties(collections)

	return PipelineResult{
		Grouped:     grouped,
		Collections: collections,
	}, nil
}

// SimulatePipelineResult extends PipelineResult with per-group detail so
// callers can inspect what happened to a specific road name/ref without
// re-running the pipeline.
type SimulatePipelineResult struct {
	PipelineResult

	// GroupDetail maps each name/ref key to the intermediate aggregation
	// state for that group. Populated only when DetailKeys is non-empty in
	// the options.
	GroupDetail map[string]*GroupAggregationDetail
}

// GroupAggregationDetail captures every intermediate step of the aggregation
// pipeline for a single name/ref group. It mirrors the stages in
// pipeline.go's processNameGroup.
type GroupAggregationDetail struct {
	// Name is the grouping key (a road name or ref tag value).
	Name string

	// InputWays is the deduplicated set of scored ways that entered the group.
	InputWays []quality.ScoredWay

	// Components is the result of FindConnectedComponents.
	Components []quality.ScoredWays

	// PerComponent holds the per-component processing details.
	PerComponent []ComponentDetail

	// Collections is the final set of RoadCollections produced by this group,
	// after penalties have been applied.
	Collections []quality.RoadCollection
}

// ComponentDetail captures the intermediate state of processing a single
// connected component within a name group.
type ComponentDetail struct {
	// InputWays is the ways in this component before ordering.
	InputWays []quality.ScoredWay

	// OrderedWays is the ways after OrderWays + SplitOrderingGaps.
	OrderedWays []quality.ScoredWay

	// DroppedByOrdering is the number of ways dropped by SplitOrderingGaps.
	DroppedByOrdering int

	// ScoreBeforeDeflection is the total score of all segments before the
	// deflection filter is applied.
	ScoreBeforeDeflection float64

	// ScoreAfterDeflection is the total score after deflection filtering.
	ScoreAfterDeflection float64

	// SegmentsZeroedByDeflection is the number of segments whose score was
	// zeroed by the deflection filter.
	SegmentsZeroedByDeflection int

	// SegmentGroups is the result of SplitAtStraightGaps: one or more
	// contiguous runs of segments, each becoming a RoadCollection.
	SegmentGroups [][]quality.ScoredSegment
}

// SimulatePipelineOptions controls what extra detail SimulatePipelineFull
// collects.
type SimulatePipelineOptions struct {
	// DetailKeys lists name/ref keys for which full aggregation detail should
	// be captured. If empty, no detail is collected (faster).
	DetailKeys []string
}

// SimulatePipelineFull runs the full scoring pipeline on cached tile data,
// exactly mirroring the production pipeline (processTilesConcurrently +
// processNameGroupsConcurrently), but single-threaded and deterministic. When
// opts.DetailKeys is non-empty, it also captures per-stage detail for the
// specified name/ref groups so callers can see exactly where roads are
// modified or dropped.
//
// This function reads from both the Overpass and score caches. Tiles not
// present in the Overpass cache are silently skipped. No network calls are
// made.
func SimulatePipelineFull(tiles []quality.Tile, cfg CacheConfig, opts SimulatePipelineOptions) (SimulatePipelineResult, error) {
	tc := cfg.tileCache()
	sc := cfg.scoreCache()

	// Phase A: load and score each tile, group by name+ref with WayID dedup.
	// This exactly mirrors processTilesConcurrently's collector loop.
	grouped := make(map[string][]quality.ScoredWay)
	seenPerGroup := make(map[string]map[int64]bool)

	for _, tile := range tiles {
		if !tc.Has(tile) {
			continue
		}
		rawData, err := tc.Read(tile)
		if err != nil {
			continue
		}

		var scoredWays []quality.ScoredWay
		if cached, hit := sc.Read(tile, rawData); hit {
			scoredWays = cached
		} else {
			ways, err := quality.ParseTileData(rawData)
			if err != nil {
				continue
			}
			result := quality.RunScorePipeline(ways)
			scoredWays = result.ScoredWays
		}

		for _, w := range scoredWays {
			for _, key := range quality.GroupKeys(w) {
				if seenPerGroup[key] == nil {
					seenPerGroup[key] = make(map[int64]bool)
				}
				if !seenPerGroup[key][w.WayID] {
					seenPerGroup[key][w.WayID] = true
					grouped[key] = append(grouped[key], w)
				}
			}
		}
	}

	// Build set of detail keys for quick lookup.
	wantDetail := make(map[string]bool, len(opts.DetailKeys))
	for _, k := range opts.DetailKeys {
		wantDetail[k] = true
	}

	// Phase B: aggregate each name group, optionally capturing detail.
	var collections []quality.RoadCollection
	details := make(map[string]*GroupAggregationDetail)

	for name, ways := range grouped {
		if wantDetail[name] {
			detail := aggregateNameGroupDetailed(name, ways)
			details[name] = detail
			collections = append(collections, detail.Collections...)
		} else {
			cols := quality.AggregateNameGroup(name, ways)
			collections = append(collections, cols...)
		}
	}

	quality.ApplyPenalties(collections)

	// Update the detail collections with post-penalty values by matching.
	for _, detail := range details {
		for i := range detail.Collections {
			for j := range collections {
				if detail.Collections[i].Name == collections[j].Name &&
					detail.Collections[i].SubIndex == collections[j].SubIndex &&
					len(detail.Collections[i].WayIDs) > 0 &&
					len(collections[j].WayIDs) > 0 &&
					detail.Collections[i].WayIDs[0] == collections[j].WayIDs[0] {
					detail.Collections[i] = collections[j]
					break
				}
			}
		}
	}

	return SimulatePipelineResult{
		PipelineResult: PipelineResult{
			Grouped:     grouped,
			Collections: collections,
		},
		GroupDetail: details,
	}, nil
}

// aggregateNameGroupDetailed is like aggregateNameGroup but captures
// intermediate state at each processing step for diagnostic inspection.
func aggregateNameGroupDetailed(name string, ways quality.ScoredWays) *GroupAggregationDetail {
	detail := &GroupAggregationDetail{
		Name:      name,
		InputWays: ways,
	}

	components := quality.FindConnectedComponents(ways, quality.ConnectedEndpointProximityM)
	detail.Components = components

	wayByID := make(map[int64]quality.ScoredWay, len(ways))
	for _, w := range ways {
		wayByID[w.WayID] = w
	}

	var nameCollections []quality.RoadCollection

	for _, comp := range components {
		cd := ComponentDetail{
			InputWays: comp,
		}

		compCopy := quality.DeepCopyWays(comp)
		ordered := quality.OrderWays(compCopy)
		chunks := quality.SplitOrderingGaps(ordered, quality.ConnectedEndpointProximityM)

		// Flatten all chunks into OrderedWays for diagnostic inspection.
		for _, chunk := range chunks {
			cd.OrderedWays = append(cd.OrderedWays, chunk...)
		}
		cd.DroppedByOrdering = 0 // no ways dropped; all chunks preserved

		for _, chunk := range chunks {
			// Deflection filter per chunk.
			flatSegs := quality.FlattenWaySegments(chunk)
			for _, seg := range flatSegs {
				cd.ScoreBeforeDeflection += seg.Score
			}
			quality.DeflectionFilterSegments(flatSegs)
			for _, seg := range flatSegs {
				cd.ScoreAfterDeflection += seg.Score
			}
			cd.SegmentsZeroedByDeflection += countZeroedSegments(flatSegs)
			quality.UnflattenWaySegments(chunk, flatSegs)

			// Straight-gap split.
			segGroups := quality.SplitAtStraightGaps(chunk, quality.StraightGapSplitM)
			cd.SegmentGroups = append(cd.SegmentGroups, segGroups...)

			for _, segs := range segGroups {
				rc := quality.BuildRoadCollection(name, wayByID, segs)
				nameCollections = append(nameCollections, rc)
			}
		}

		detail.PerComponent = append(detail.PerComponent, cd)
	}

	for i := range nameCollections {
		nameCollections[i].SubIndex = i
	}
	detail.Collections = nameCollections

	return detail
}

// SegmentGroupBBox returns the bounding box of a segment group's coordinates.
func SegmentGroupBBox(segs []quality.ScoredSegment) BBox {
	var coords []geo.Coord
	for _, seg := range segs {
		coords = append(coords, seg.Start, seg.End)
	}
	return BBoxForCoords(coords, 0)
}

// SegmentGroupEndpoints returns the first start coord and last end coord of a
// segment group.
func SegmentGroupEndpoints(segs []quality.ScoredSegment) (start, end geo.Coord) {
	if len(segs) == 0 {
		return geo.Coord{}, geo.Coord{}
	}
	return segs[0].Start, segs[len(segs)-1].End
}

// SegmentGroupWayIDs returns the unique way IDs present in a segment group,
// in first-seen order.
func SegmentGroupWayIDs(segs []quality.ScoredSegment) []int64 {
	seen := make(map[int64]bool)
	var ids []int64
	for _, seg := range segs {
		if !seen[seg.WayID] {
			seen[seg.WayID] = true
			ids = append(ids, seg.WayID)
		}
	}
	return ids
}

// countZeroedSegments counts segments that have Tier==0 and Score==0 in a flat
// segment slice. This is an approximation of segments modified by the
// deflection filter (segments that were tier>0 before but got zeroed).
func countZeroedSegments(segs []quality.ScoredSegment) int {
	count := 0
	for _, seg := range segs {
		if seg.Tier == 0 && seg.Score == 0 {
			count++
		}
	}
	return count
}
