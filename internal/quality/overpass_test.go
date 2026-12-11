package quality

import (
	"testing"

	"github.com/yardbirdsax/twisty/internal/geo"
)

// --- BoundingBox ---

// --- IsDisqualifying ---

// --- HighwayTypePenalty ---

// --- LocalBonus ---

// --- PenaltyFactor ---

// --- NearestWay ---

func TestNearestWayFound(t *testing.T) {
	ways := []Way{
		{
			Tags:     map[string]string{"highway": "primary"},
			Geometry: []geo.Coord{{Lat: 40.0, Lon: -74.0}},
		},
	}
	p := geo.Coord{Lat: 40.0001, Lon: -74.0001} // very close
	w := NearestWay(p, ways, 50.0)
	if w == nil {
		t.Error("expected a way within 50m, got nil")
	}
}

func TestNearestWayNotFound(t *testing.T) {
	ways := []Way{
		{
			Tags:     map[string]string{"highway": "primary"},
			Geometry: []geo.Coord{{Lat: 40.0, Lon: -74.0}},
		},
	}
	p := geo.Coord{Lat: 41.0, Lon: -75.0} // far away
	w := NearestWay(p, ways, 30.0)
	if w != nil {
		t.Error("expected nil for distant point")
	}
}

func TestNearestWayEmpty(t *testing.T) {
	w := NearestWay(geo.Coord{Lat: 40.0, Lon: -74.0}, nil, 30.0)
	if w != nil {
		t.Error("expected nil for empty ways")
	}
}

// --- FetchWays (via httptest) ---

// --- ApplyQuality ---
