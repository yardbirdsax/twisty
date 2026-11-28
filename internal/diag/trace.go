package diag

import (
	"fmt"
	"strings"

	"github.com/yardbirdsax/twisty/internal/quality"
)

// TraceStep records what happened at a single pipeline stage.
type TraceStep struct {
	Stage       string
	Description string
	WayCount    int
	SegCount    int
	TotalScore  float64
	TotalLength float64
	Details     string // free-form details about what happened at this stage
}

// TraceResult holds the full trace of a road through the pipeline.
type TraceResult struct {
	Name  string
	Steps []TraceStep
}

// TraceRoad follows a specific road (identified by name or ref) through each
// pipeline stage and returns a structured trace. The function reads only from
// the cache; no network calls are made. Tiles without cached data are silently
// skipped, so calling this function with an incomplete cache will simply show
// fewer ways at the overpass_cache stage.
func TraceRoad(name string, tiles []quality.Tile, cfg CacheConfig) (TraceResult, error) {
	result := TraceResult{Name: name}
	addStep := func(s TraceStep) {
		result.Steps = append(result.Steps, s)
	}

	tc := cfg.tileCache()
	sc := cfg.scoreCache()

	// -----------------------------------------------------------------------
	// Stage 1: overpass_cache — raw ways in the cache matching by name or ref.
	// -----------------------------------------------------------------------
	var rawWays []quality.Way
	seenRawID := make(map[int64]bool)
	for _, tile := range tiles {
		if !tc.Has(tile) {
			continue
		}
		data, err := tc.Read(tile)
		if err != nil {
			continue
		}
		ways, err := quality.ParseTileData(data)
		if err != nil {
			continue
		}
		for _, w := range ways {
			if !matchesNameOrRef(w.Tags, name) {
				continue
			}
			if w.ID != 0 && seenRawID[w.ID] {
				continue
			}
			if w.ID != 0 {
				seenRawID[w.ID] = true
			}
			rawWays = append(rawWays, w)
		}
	}

	var overpassDetails strings.Builder
	for _, w := range rawWays {
		bb := WayGeoBounds(w)
		fmt.Fprintf(&overpassDetails, "Way %d %q (ref=%s) highway=%s nodes=%d\n",
			w.ID, w.Tags["name"], w.Tags["ref"], w.Tags["highway"], len(w.Geometry))
		fmt.Fprintf(&overpassDetails, "  Geo bounds: lat=[%.4f,%.4f] lon=[%.4f,%.4f]\n",
			bb.South, bb.North, bb.West, bb.East)
	}

	addStep(TraceStep{
		Stage:       "overpass_cache",
		Description: fmt.Sprintf("Raw ways matching name/ref %q found in cache", name),
		WayCount:    len(rawWays),
		Details:     overpassDetails.String(),
	})

	// -----------------------------------------------------------------------
	// Stage 2: hard_filter — apply HardFilter to matching raw ways.
	// -----------------------------------------------------------------------
	filtered := quality.HardFilter(rawWays)
	var filterDetails strings.Builder
	dropped := len(rawWays) - len(filtered)
	if dropped > 0 {
		fmt.Fprintf(&filterDetails, "%d ways removed by hard filter\n", dropped)
		for _, w := range rawWays {
			kept := false
			for _, f := range filtered {
				if f.ID == w.ID {
					kept = true
					break
				}
			}
			if !kept {
				fmt.Fprintf(&filterDetails, "  Dropped Way %d: surface=%s access=%s motor_vehicle=%s highway=%s\n",
					w.ID, w.Tags["surface"], w.Tags["access"], w.Tags["motor_vehicle"], w.Tags["highway"])
			}
		}
	}

	addStep(TraceStep{
		Stage:       "hard_filter",
		Description: fmt.Sprintf("%d of %d ways survived hard filter", len(filtered), len(rawWays)),
		WayCount:    len(filtered),
		Details:     filterDetails.String(),
	})

	// -----------------------------------------------------------------------
	// Stage 3: scoring — run curvature scoring on the hard-filtered ways.
	// Use the score cache if available; otherwise score inline.
	// -----------------------------------------------------------------------
	// Collect scored ways for matching raw ways from each tile (cache-aware).
	var scoredWays []quality.ScoredWay
	seenScoredID := make(map[int64]bool)

	for _, tile := range tiles {
		if !tc.Has(tile) {
			continue
		}
		rawData, err := tc.Read(tile)
		if err != nil {
			continue
		}

		// Try score cache first.
		var tileScoredWays []quality.ScoredWay
		if cached, hit := sc.Read(tile, rawData); hit {
			tileScoredWays = cached
		} else {
			ways, err := quality.ParseTileData(rawData)
			if err != nil {
				continue
			}
			pipeResult := quality.RunScorePipeline(ways)
			tileScoredWays = pipeResult.ScoredWays
		}

		for _, sw := range tileScoredWays {
			if !matchesNameOrRef(sw.Tags, name) {
				continue
			}
			if sw.WayID != 0 && seenScoredID[sw.WayID] {
				continue
			}
			if sw.WayID != 0 {
				seenScoredID[sw.WayID] = true
			}
			scoredWays = append(scoredWays, sw)
		}
	}

	// Compute tier distribution and total score.
	tierCounts := make(map[int]int)
	totalSegs := 0
	totalScore := 0.0
	totalLength := 0.0
	for _, sw := range scoredWays {
		for _, seg := range sw.Segments {
			tierCounts[seg.Tier]++
			totalSegs++
			totalScore += seg.Score
			totalLength += seg.Length
		}
	}

	var scoringDetails strings.Builder
	fmt.Fprintf(&scoringDetails, "Total segments: %d\n", totalSegs)
	fmt.Fprintf(&scoringDetails, "Tier distribution: tier0=%d tier1=%d tier2=%d tier3=%d tier4=%d\n",
		tierCounts[0], tierCounts[1], tierCounts[2], tierCounts[3], tierCounts[4])
	fmt.Fprintf(&scoringDetails, "Total score: %.1f  Total length: %.0f m\n", totalScore, totalLength)

	addStep(TraceStep{
		Stage:       "scoring",
		Description: fmt.Sprintf("%d scored ways, total score=%.1f", len(scoredWays), totalScore),
		WayCount:    len(scoredWays),
		SegCount:    totalSegs,
		TotalScore:  totalScore,
		TotalLength: totalLength,
		Details:     scoringDetails.String(),
	})

	// -----------------------------------------------------------------------
	// Stage 4: grouping — group by name+ref and deduplicate by WayID.
	// (Simulates the collector loop in processTilesConcurrently.)
	// -----------------------------------------------------------------------
	// Collect all scored ways from all tiles first, then group.
	allScoredWays := scoredWays // already deduplicated above

	// GroupWays groups by name and ref; a way can appear in both groups.
	allGrouped := quality.GroupWays(allScoredWays)
	groupWays, groupExists := allGrouped[name]

	var groupDetails strings.Builder
	if !groupExists {
		fmt.Fprintf(&groupDetails, "No group found for key %q\n", name)
		// The road is unnamed under this key; check what keys exist.
		for key, ways := range allGrouped {
			fmt.Fprintf(&groupDetails, "  Available group %q: %d ways\n", key, len(ways))
		}
	} else {
		// Dedup within group (as processTilesConcurrently does).
		seenGroup := make(map[int64]bool)
		var dedupedGroup []quality.ScoredWay
		for _, w := range groupWays {
			if !seenGroup[w.WayID] {
				seenGroup[w.WayID] = true
				dedupedGroup = append(dedupedGroup, w)
			}
		}
		groupWays = dedupedGroup
		fmt.Fprintf(&groupDetails, "%d ways in group %q after dedup\n", len(groupWays), name)
		for _, w := range groupWays {
			fmt.Fprintf(&groupDetails, "  Way %d %q highway=%s segments=%d\n",
				w.WayID, w.Tags["name"], w.Tags["highway"], len(w.Segments))
		}
	}

	if groupWays == nil {
		groupWays = []quality.ScoredWay{}
	}

	addStep(TraceStep{
		Stage:       "grouping",
		Description: fmt.Sprintf("%d ways in name group %q", len(groupWays), name),
		WayCount:    len(groupWays),
		Details:     groupDetails.String(),
	})

	// -----------------------------------------------------------------------
	// Stage 5: connected_components.
	// -----------------------------------------------------------------------
	components := quality.FindConnectedComponents(groupWays, quality.ConnectedEndpointProximityM)

	var compDetails strings.Builder
	fmt.Fprintf(&compDetails, "%d connected component(s)\n", len(components))
	for i, comp := range components {
		compLen := 0.0
		for _, w := range comp {
			for _, seg := range w.Segments {
				compLen += seg.Length
			}
		}
		fmt.Fprintf(&compDetails, "  Component %d: %d ways, %.0f m\n", i, len(comp), compLen)
	}

	addStep(TraceStep{
		Stage:       "connected_components",
		Description: fmt.Sprintf("%d connected component(s) from %d ways", len(components), len(groupWays)),
		WayCount:    len(groupWays),
		Details:     compDetails.String(),
	})

	// -----------------------------------------------------------------------
	// Stage 6: ordering & gap splitting.
	// -----------------------------------------------------------------------
	var allOrderedWays []quality.ScoredWay
	var orderDetails strings.Builder
	for i, comp := range components {
		compCopy := quality.DeepCopyWays(comp)
		ordered := quality.OrderWays(compCopy)
		chunks := quality.SplitOrderingGaps(ordered, quality.ConnectedEndpointProximityM)
		totalAfter := 0
		for _, c := range chunks {
			totalAfter += len(c)
			allOrderedWays = append(allOrderedWays, c...)
		}
		fmt.Fprintf(&orderDetails, "  Component %d: %d ways before gap split, %d chunk(s) with %d total ways after\n",
			i, len(ordered), len(chunks), totalAfter)
	}

	addStep(TraceStep{
		Stage:       "ordering",
		Description: fmt.Sprintf("%d ways after ordering and gap splitting across %d component(s)", len(allOrderedWays), len(components)),
		WayCount:    len(allOrderedWays),
		Details:     orderDetails.String(),
	})

	// -----------------------------------------------------------------------
	// Stage 7: deflection_filter — per-component, on the full assembled chain.
	// We need to redo this per chunk to mirror what aggregateNameGroup does.
	// -----------------------------------------------------------------------
	// Redo ordering per component so we can apply deflection on each chunk.
	type compOrdered struct {
		ordered []quality.ScoredWay
	}
	var perCompOrdered []compOrdered
	for _, comp := range components {
		compCopy := quality.DeepCopyWays(comp)
		ordered := quality.OrderWays(compCopy)
		chunks := quality.SplitOrderingGaps(ordered, quality.ConnectedEndpointProximityM)
		for _, chunk := range chunks {
			perCompOrdered = append(perCompOrdered, compOrdered{ordered: chunk})
		}
	}

	scoreBeforeDeflection := 0.0
	scoreAfterDeflection := 0.0
	segsZeroedByDeflection := 0

	var deflectDetails strings.Builder
	for i, pco := range perCompOrdered {
		flatSegs := quality.FlattenWaySegments(pco.ordered)
		before := 0.0
		for _, seg := range flatSegs {
			before += seg.Score
		}
		quality.DeflectionFilterSegments(flatSegs)
		after := 0.0
		zeroed := 0
		for _, seg := range flatSegs {
			after += seg.Score
			if seg.Score == 0 && seg.Tier != 0 {
				// Was non-zero before but zeroed by deflection.
				zeroed++
			}
		}
		// Re-count: segments whose score is now 0 but whose tier became 0 via filter.
		// A simpler proxy: count segments that changed tier to 0.
		zerodCount := 0
		for j, seg := range flatSegs {
			_ = j
			if seg.Tier == 0 && seg.Score == 0 {
				zerodCount++
			}
		}
		scoreBeforeDeflection += before
		scoreAfterDeflection += after
		segsZeroedByDeflection += zeroed
		fmt.Fprintf(&deflectDetails, "  Component %d: score before=%.1f after=%.1f (zeroed=%d)\n",
			i, before, after, zeroed)
		quality.UnflattenWaySegments(pco.ordered, flatSegs)
	}

	addStep(TraceStep{
		Stage:       "deflection_filter",
		Description: fmt.Sprintf("score before=%.1f after=%.1f (%d segments zeroed)", scoreBeforeDeflection, scoreAfterDeflection, segsZeroedByDeflection),
		TotalScore:  scoreAfterDeflection,
		Details:     deflectDetails.String(),
	})

	// -----------------------------------------------------------------------
	// Stage 8: straight_gap_split — split at runs of zero-score > StraightGapSplitM.
	// -----------------------------------------------------------------------
	var allSegGroups [][]quality.ScoredSegment
	var splitDetails strings.Builder
	for i, pco := range perCompOrdered {
		segGroups := quality.SplitAtStraightGaps(pco.ordered, quality.StraightGapSplitM)
		fmt.Fprintf(&splitDetails, "  Component %d: %d segment group(s) after straight-gap split\n", i, len(segGroups))
		for j, grp := range segGroups {
			grpLen := 0.0
			grpScore := 0.0
			for _, seg := range grp {
				grpLen += seg.Length
				grpScore += seg.Score
			}
			fmt.Fprintf(&splitDetails, "    Group %d: %d segs, %.0f m, score=%.1f\n", j, len(grp), grpLen, grpScore)
		}
		allSegGroups = append(allSegGroups, segGroups...)
	}

	addStep(TraceStep{
		Stage:       "straight_gap_split",
		Description: fmt.Sprintf("%d collection(s) after splitting at straight gaps", len(allSegGroups)),
		WayCount:    len(allSegGroups),
		Details:     splitDetails.String(),
	})

	// -----------------------------------------------------------------------
	// Stage 9: penalties.
	// -----------------------------------------------------------------------
	// Build RoadCollections from the segment groups.
	wayByID := make(map[int64]quality.ScoredWay, len(groupWays))
	for _, w := range groupWays {
		wayByID[w.WayID] = w
	}

	var prepenaltyCollections []quality.RoadCollection
	for _, segs := range allSegGroups {
		rc := quality.BuildRoadCollection(name, wayByID, segs)
		prepenaltyCollections = append(prepenaltyCollections, rc)
	}
	for i := range prepenaltyCollections {
		prepenaltyCollections[i].SubIndex = i
	}
	quality.ApplyPenalties(prepenaltyCollections)

	var penaltyDetails strings.Builder
	for i, rc := range prepenaltyCollections {
		fmt.Fprintf(&penaltyDetails,
			"  Collection %d: highway types=%v penalty factor=%.2f score before=%.1f penalized=%.1f\n",
			i, rc.HighwayTypes, rc.HighwayPenaltyFactor, rc.TotalScore, rc.PenalizedScore)
	}

	addStep(TraceStep{
		Stage:       "penalties",
		Description: fmt.Sprintf("%d collection(s) after penalty application", len(prepenaltyCollections)),
		WayCount:    len(prepenaltyCollections),
		Details:     penaltyDetails.String(),
	})

	// -----------------------------------------------------------------------
	// Stage 10: output_filter — minScore=0, minLength=MinRoadLengthM.
	// -----------------------------------------------------------------------
	const minScore = 0.0

	var outputDetails strings.Builder
	passed := 0
	for i, rc := range prepenaltyCollections {
		passScore := rc.PenalizedScore > minScore
		passLength := rc.TotalLength >= quality.MinRoadLengthM
		passes := passScore && passLength
		if passes {
			passed++
		}
		status := "PASS"
		if !passes {
			status = "FAIL"
		}
		fmt.Fprintf(&outputDetails,
			"  Collection %d [%s]: penalized_score=%.1f (>%.1f: %v) length=%.0f m (>=%.0f m: %v)\n",
			i, status,
			rc.PenalizedScore, minScore, passScore,
			rc.TotalLength, quality.MinRoadLengthM, passLength)
	}

	addStep(TraceStep{
		Stage:       "output_filter",
		Description: fmt.Sprintf("%d of %d collection(s) pass output filter", passed, len(prepenaltyCollections)),
		WayCount:    passed,
		Details:     outputDetails.String(),
	})

	return result, nil
}
