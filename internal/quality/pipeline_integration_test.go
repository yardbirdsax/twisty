package quality

import (
	"testing"

	"github.com/yardbirdsax/twisty/internal/geo"
)

// ---------------------------------------------------------------------------
// Test fixtures — synthetic ScoredWay data representing realistic road scenarios
// All coordinates use the Vermont area (~44°N, ~-72°W).
// ---------------------------------------------------------------------------

// makeScoredSegment creates a ScoredSegment with explicit coordinates and scoring.
func makeScoredSegment(wayID int64, tier int, startLat, startLon, endLat, endLon, length float64) ScoredSegment {
	_, weight := AssignTier(float64(radiusForTier(tier)))
	score := length * weight
	return ScoredSegment{
		WayID:  wayID,
		Tier:   tier,
		Weight: weight,
		Length: length,
		Score:  score,
		Start:  geo.Coord{Lat: startLat, Lon: startLon},
		End:    geo.Coord{Lat: endLat, Lon: endLon},
	}
}

// radiusForTier returns a representative radius for a given tier (used for weight lookup).
func radiusForTier(tier int) float64 {
	switch tier {
	case 4:
		return 20.0
	case 3:
		return 45.0
	case 2:
		return 80.0
	case 1:
		return 130.0
	default:
		return 500.0 // tier 0 — straight
	}
}

// fixtureConnectedWays builds a chain of ScoredWays that share endpoints, starting at
// (startLat, startLon) and advancing in an alternating NE/NW zigzag pattern.
// Each way gets one segment of the specified tier with the given length.
// The zigzag ensures cumulative bearing change > 20° so segments survive the deflection filter.
func fixtureConnectedWays(startID int64, name, highway string, startLat, startLon float64, count int, tier int, segLength float64) ScoredWays {
	const (
		latPerM = 1.0 / 111000.0
		lonPerM = 1.0 / 78500.0
	)
	_, weight := AssignTier(float64(radiusForTier(tier)))
	ways := make(ScoredWays, count)
	lat := startLat
	lon := startLon
	for i := range count {
		var dLat, dLon float64
		if i%2 == 0 {
			// Bearing ~45° NE
			dLat = segLength * 0.707 * latPerM
			dLon = segLength * 0.707 * lonPerM
		} else {
			// Bearing ~315° NW
			dLat = segLength * 0.707 * latPerM
			dLon = -segLength * 0.707 * lonPerM
		}
		endLat := lat + dLat
		endLon := lon + dLon
		l := geo.Haversine(geo.Coord{Lat: lat, Lon: lon}, geo.Coord{Lat: endLat, Lon: endLon})
		seg := ScoredSegment{
			WayID:  startID + int64(i),
			Tier:   tier,
			Weight: weight,
			Length: l,
			Score:  l * weight,
			Start:  geo.Coord{Lat: lat, Lon: lon},
			End:    geo.Coord{Lat: endLat, Lon: endLon},
		}
		ways[i] = ScoredWay{
			WayID:    startID + int64(i),
			Tags:     map[string]string{"name": name, "highway": highway},
			Segments: []ScoredSegment{seg},
		}
		lat = endLat
		lon = endLon
	}
	return ways
}

// fixtureTwistyMountainPass builds "Mountain Pass Rd" — 18 connected ways with
// mixed tier 2-4 segments, highway type "secondary".
// Each segment is 300 m so total length = 5,400 m > MinRoadLengthM (4,828 m).
// Uses a zigzag path so the deflection filter retains scored segments.
func fixtureTwistyMountainPass() ScoredWays {
	const (
		name     = "Mountain Pass Rd"
		highway  = "secondary"
		startLat = 44.10
		startLon = -72.50
		segLen   = 300.0
		latPerM  = 1.0 / 111000.0
		lonPerM  = 1.0 / 78500.0
	)
	var ways ScoredWays
	tiers := []int{2, 3, 4, 2, 3, 4, 2, 3, 2, 3, 4, 3, 2, 4, 3, 2, 3, 4}
	lat := startLat
	lon := startLon
	for i, tier := range tiers {
		_, weight := AssignTier(float64(radiusForTier(tier)))
		var dLat, dLon float64
		if i%2 == 0 {
			dLat = segLen * 0.707 * latPerM
			dLon = segLen * 0.707 * lonPerM
		} else {
			dLat = segLen * 0.707 * latPerM
			dLon = -segLen * 0.707 * lonPerM
		}
		endLat := lat + dLat
		endLon := lon + dLon
		l := geo.Haversine(geo.Coord{Lat: lat, Lon: lon}, geo.Coord{Lat: endLat, Lon: endLon})
		seg := ScoredSegment{
			WayID:  int64(100 + i),
			Tier:   tier,
			Weight: weight,
			Length: l,
			Score:  l * weight,
			Start:  geo.Coord{Lat: lat, Lon: lon},
			End:    geo.Coord{Lat: endLat, Lon: endLon},
		}
		ways = append(ways, ScoredWay{
			WayID:    int64(100 + i),
			Tags:     map[string]string{"name": name, "highway": highway},
			Segments: []ScoredSegment{seg},
		})
		lat = endLat
		lon = endLon
	}
	return ways
}

// fixtureInterstate builds "Interstate 90" — 10 connected ways, mostly tier 0
// with a few tier 2-3 segments representing on-ramps, highway type "motorway".
// Each segment is 500 m so total length = 5,000 m > MinRoadLengthM (4,828 m).
// Uses a zigzag path so the scored (non-zero-tier) segments survive the deflection filter.
func fixtureInterstate() ScoredWays {
	const (
		name     = "Interstate 90"
		highway  = "motorway"
		startLat = 44.20
		startLon = -72.40
		segLen   = 500.0
		latPerM  = 1.0 / 111000.0
		lonPerM  = 1.0 / 78500.0
	)
	tiers := []int{0, 0, 2, 3, 0, 0, 0, 2, 0, 0}
	var ways ScoredWays
	lat := startLat
	lon := startLon
	for i, tier := range tiers {
		_, weight := AssignTier(float64(radiusForTier(tier)))
		var dLat, dLon float64
		if i%2 == 0 {
			dLat = segLen * 0.707 * latPerM
			dLon = segLen * 0.707 * lonPerM
		} else {
			dLat = segLen * 0.707 * latPerM
			dLon = -segLen * 0.707 * lonPerM
		}
		endLat := lat + dLat
		endLon := lon + dLon
		l := geo.Haversine(geo.Coord{Lat: lat, Lon: lon}, geo.Coord{Lat: endLat, Lon: endLon})
		seg := ScoredSegment{
			WayID:  int64(200 + i),
			Tier:   tier,
			Weight: weight,
			Length: l,
			Score:  l * weight,
			Start:  geo.Coord{Lat: lat, Lon: lon},
			End:    geo.Coord{Lat: endLat, Lon: endLon},
		}
		ways = append(ways, ScoredWay{
			WayID:    int64(200 + i),
			Tags:     map[string]string{"name": name, "highway": highway},
			Segments: []ScoredSegment{seg},
		})
		lat = endLat
		lon = endLon
	}
	return ways
}

// fixtureRoute100 builds "Route 100" — two clusters of twisty ways separated by
// a long straight gap (> StraightGapSplitM = 2414 m), highway type "tertiary".
// The gap is represented by a single tier-0 segment of 2600 m.
// Each cluster has 5 ways × 1,000 m = 5,000 m > MinRoadLengthM (4,828 m).
// Uses a zigzag path so the scored segments survive the deflection filter.
func fixtureRoute100() ScoredWays {
	const (
		name     = "Route 100"
		highway  = "tertiary"
		startLat = 44.30
		startLon = -72.60
		segLen   = 1000.0
		latPerM  = 1.0 / 111000.0
		lonPerM  = 1.0 / 78500.0
	)

	var ways ScoredWays
	lat := startLat
	lon := startLon

	_, weight2 := AssignTier(float64(radiusForTier(2)))
	_, weight3 := AssignTier(float64(radiusForTier(3)))

	// First cluster: 5 twisty ways, each ~1,000 m (total ~5,000 m > MinRoadLengthM)
	for i := range 5 {
		var dLat, dLon float64
		if i%2 == 0 {
			dLat = segLen * 0.707 * latPerM
			dLon = segLen * 0.707 * lonPerM
		} else {
			dLat = segLen * 0.707 * latPerM
			dLon = -segLen * 0.707 * lonPerM
		}
		endLat := lat + dLat
		endLon := lon + dLon
		l := geo.Haversine(geo.Coord{Lat: lat, Lon: lon}, geo.Coord{Lat: endLat, Lon: endLon})
		seg := ScoredSegment{
			WayID:  int64(300 + i),
			Tier:   2,
			Weight: weight2,
			Length: l,
			Score:  l * weight2,
			Start:  geo.Coord{Lat: lat, Lon: lon},
			End:    geo.Coord{Lat: endLat, Lon: endLon},
		}
		ways = append(ways, ScoredWay{
			WayID:    int64(300 + i),
			Tags:     map[string]string{"name": name, "highway": highway},
			Segments: []ScoredSegment{seg},
		})
		lat = endLat
		lon = endLon
	}

	// Gap: one way with a single tier-0 segment of 2600 m (> StraightGapSplitM)
	gapLen := 2600.0
	gapEndLat := lat + gapLen*latPerM
	gapSeg := ScoredSegment{
		WayID:  305,
		Tier:   0,
		Weight: TierWeight0,
		Length: gapLen,
		Score:  0,
		Start:  geo.Coord{Lat: lat, Lon: lon},
		End:    geo.Coord{Lat: gapEndLat, Lon: lon},
	}
	ways = append(ways, ScoredWay{
		WayID:    305,
		Tags:     map[string]string{"name": name, "highway": highway},
		Segments: []ScoredSegment{gapSeg},
	})
	lat = gapEndLat
	// lon stays the same after the straight gap

	// Second cluster: 5 more twisty ways, each ~1,000 m (total ~5,000 m > MinRoadLengthM)
	for i := range 5 {
		var dLat, dLon float64
		if i%2 == 0 {
			dLat = segLen * 0.707 * latPerM
			dLon = segLen * 0.707 * lonPerM
		} else {
			dLat = segLen * 0.707 * latPerM
			dLon = -segLen * 0.707 * lonPerM
		}
		endLat := lat + dLat
		endLon := lon + dLon
		l := geo.Haversine(geo.Coord{Lat: lat, Lon: lon}, geo.Coord{Lat: endLat, Lon: endLon})
		seg := ScoredSegment{
			WayID:  int64(306 + i),
			Tier:   3,
			Weight: weight3,
			Length: l,
			Score:  l * weight3,
			Start:  geo.Coord{Lat: lat, Lon: lon},
			End:    geo.Coord{Lat: endLat, Lon: endLon},
		}
		ways = append(ways, ScoredWay{
			WayID:    int64(306 + i),
			Tags:     map[string]string{"name": name, "highway": highway},
			Segments: []ScoredSegment{seg},
		})
		lat = endLat
		lon = endLon
	}

	return ways
}

// fixtureMainStreet builds two geographically disconnected clusters both named
// "Main Street". Cluster A is in Vermont, cluster B is in North Carolina.
// Each cluster has 4 ways × 1,250 m = 5,000 m > MinRoadLengthM (4,828 m).
func fixtureMainStreet() ScoredWays {
	const name = "Main Street"

	// Cluster A: 4 ways in Vermont area, each 1,250 m (total 5,000 m > MinRoadLengthM)
	clusterA := fixtureConnectedWays(400, name, "residential", 44.40, -72.70, 4, 2, 1250.0)

	// Cluster B: 4 ways in North Carolina — far enough that they form a separate component
	clusterB := fixtureConnectedWays(410, name, "residential", 36.00, -80.00, 4, 2, 1250.0)

	return append(clusterA, clusterB...)
}

// fixtureUnnamedRoad builds ways with no "name" tag.
func fixtureUnnamedRoad() ScoredWays {
	return ScoredWays{
		{
			WayID: 500,
			Tags:  map[string]string{"highway": "tertiary"}, // no "name"
			Segments: []ScoredSegment{
				makeScoredSegment(500, 2, 44.50, -72.80, 44.501, -72.80, 200.0),
			},
		},
	}
}

// fixtureSpecialCharsRoad builds a road with special characters in its name.
// Uses multiple short segments with zigzag bearing changes to survive the deflection filter.
// Total length ≈ 5,600 m > MinRoadLengthM (4,828 m).
func fixtureSpecialCharsRoad() ScoredWays {
	const (
		latPerM = 1.0 / 111000.0
		lonPerM = 1.0 / 78500.0
		segLen  = 400.0 // 14 segs × 400m ≈ 5600m
	)
	_, weight2 := AssignTier(float64(radiusForTier(2)))
	_, weight3 := AssignTier(float64(radiusForTier(3)))

	segs := make([]ScoredSegment, 14)
	lat := 44.55
	lon := -72.85
	for i := range 14 {
		tier := 2
		weight := weight2
		if i >= 7 {
			tier = 3
			weight = weight3
		}
		var dLat, dLon float64
		if i%2 == 0 {
			dLat = segLen * 0.707 * latPerM
			dLon = segLen * 0.707 * lonPerM
		} else {
			dLat = segLen * 0.707 * latPerM
			dLon = -segLen * 0.707 * lonPerM
		}
		endLat := lat + dLat
		endLon := lon + dLon
		l := geo.Haversine(geo.Coord{Lat: lat, Lon: lon}, geo.Coord{Lat: endLat, Lon: endLon})
		segs[i] = ScoredSegment{
			WayID:  600,
			Tier:   tier,
			Weight: weight,
			Length: l,
			Score:  l * weight,
			Start:  geo.Coord{Lat: lat, Lon: lon},
			End:    geo.Coord{Lat: endLat, Lon: endLon},
		}
		lat = endLat
		lon = endLon
	}

	return ScoredWays{
		{
			WayID:    600,
			Tags:     map[string]string{"name": "Route 9 & 20", "highway": "secondary"},
			Segments: segs,
		},
	}
}

// fixtureAllTierZeroRoad builds a road whose all segments are tier 0.
// Length = 5,000 m > MinRoadLengthM (4,828 m) so it passes the length filter.
func fixtureAllTierZeroRoad() ScoredWays {
	return ScoredWays{
		{
			WayID: 700,
			Tags:  map[string]string{"name": "Flat Street", "highway": "residential"},
			Segments: []ScoredSegment{
				{WayID: 700, Tier: 0, Weight: 0, Length: 5000, Score: 0,
					Start: geo.Coord{Lat: 44.60, Lon: -72.90},
					End:   geo.Coord{Lat: 44.645, Lon: -72.90}},
			},
		},
	}
}

// allFixtures returns all fixture ways combined.
func allFixtures() ScoredWays {
	var all ScoredWays
	all = append(all, fixtureTwistyMountainPass()...)
	all = append(all, fixtureInterstate()...)
	all = append(all, fixtureRoute100()...)
	all = append(all, fixtureMainStreet()...)
	all = append(all, fixtureUnnamedRoad()...)
	all = append(all, fixtureSpecialCharsRoad()...)
	all = append(all, fixtureAllTierZeroRoad()...)
	return all
}

// ---------------------------------------------------------------------------
// Integration Tests
// ---------------------------------------------------------------------------

// TestPipelineIntegration_AggregationCorrectness verifies per-road behavior.
func TestPipelineIntegration_AggregationCorrectness(t *testing.T) {
	ways := allFixtures()
	collections := Aggregate(ways)
	ApplyPenalties(collections)

	// Helper: find all collections by name prefix.
	findByName := func(name string) []RoadCollection {
		var found []RoadCollection
		for _, c := range collections {
			if c.Name == name {
				found = append(found, c)
			}
		}
		return found
	}

	// "Mountain Pass Rd" — must appear as exactly one collection with a high score.
	t.Run("MountainPassRd_OneCollection", func(t *testing.T) {
		matches := findByName("Mountain Pass Rd")
		if len(matches) != 1 {
			t.Fatalf("expected 1 collection for 'Mountain Pass Rd', got %d", len(matches))
		}
		if matches[0].TotalScore == 0 {
			t.Error("Mountain Pass Rd should have a non-zero score")
		}
	})

	// "Interstate 90" — must have penalty applied (HighwayPenalty["motorway"] = 0.3).
	t.Run("Interstate90_PenaltyApplied", func(t *testing.T) {
		matches := findByName("Interstate 90")
		if len(matches) == 0 {
			t.Fatal("expected at least one collection for 'Interstate 90'")
		}
		verifiedNonZero := 0
		for _, rc := range matches {
			if rc.TotalScore == 0 {
				continue // straight segments only; no penalty to verify
			}
			verifiedNonZero++
			wantFactor := 0.3
			if rc.HighwayPenaltyFactor != wantFactor {
				t.Errorf("Interstate 90: HighwayPenaltyFactor = %v, want %v", rc.HighwayPenaltyFactor, wantFactor)
			}
			if rc.PenalizedScore >= rc.TotalScore {
				t.Errorf("Interstate 90: PenalizedScore (%v) should be less than TotalScore (%v)", rc.PenalizedScore, rc.TotalScore)
			}
		}
		// The fixture contains tier-2 and tier-3 on-ramp segments, so at least one
		// non-zero-score collection must have been verified. If this assertion fails,
		// the fixture has changed or the penalty logic is broken.
		if verifiedNonZero == 0 {
			t.Error("Interstate 90: no non-zero-score collections were verified; penalty assertion never executed")
		}
	})

	// "Route 100" — must be split into exactly two collections (straight gap > 2414 m).
	t.Run("Route100_SplitIntoTwo", func(t *testing.T) {
		matches := findByName("Route 100")
		if len(matches) != 2 {
			t.Errorf("expected 2 collections for 'Route 100' (straight gap split), got %d", len(matches))
		}
	})

	// "Main Street" — two geographically disconnected clusters → two collections.
	t.Run("MainStreet_TwoDisconnected", func(t *testing.T) {
		matches := findByName("Main Street")
		if len(matches) != 2 {
			t.Errorf("expected 2 collections for 'Main Street' (disconnected), got %d", len(matches))
		}
	})

	// Unnamed road — must not appear in any collection.
	t.Run("UnnamedRoad_Excluded", func(t *testing.T) {
		for _, rc := range collections {
			for _, id := range rc.WayIDs {
				if id == 500 {
					t.Errorf("unnamed road (way ID 500) should not appear in any collection")
				}
			}
		}
	})
}

// TestPipelineIntegration_SubIndexAssignment verifies DisplayName uses sub-indices correctly.
func TestPipelineIntegration_SubIndexAssignment(t *testing.T) {
	// Use Route 100 which splits into two collections.
	ways := fixtureRoute100()
	collections := Aggregate(ways)
	ApplyPenalties(collections)

	route100 := make([]RoadCollection, 0)
	for _, rc := range collections {
		if rc.Name == "Route 100" {
			route100 = append(route100, rc)
		}
	}
	if len(route100) != 2 {
		t.Fatalf("expected 2 Route 100 collections, got %d", len(route100))
	}

	// One should have sub-index 0 (bare name), one should have sub-index 1 (with suffix).
	subIndices := map[int]bool{}
	for _, rc := range route100 {
		subIndices[rc.SubIndex] = true
	}
	if !subIndices[0] || !subIndices[1] {
		t.Errorf("expected sub-indices 0 and 1, got %v", subIndices)
	}

	displayNames := map[string]bool{}
	for _, rc := range route100 {
		displayNames[rc.DisplayName()] = true
	}
	if !displayNames["Route 100"] {
		t.Error("expected display name 'Route 100' for sub-index 0")
	}
	if !displayNames["Route 100 (2)"] {
		t.Error("expected display name 'Route 100 (2)' for sub-index 1")
	}
}
