package quality

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/yardbirdsax/twisty/internal/geo"
	"github.com/yardbirdsax/twisty/internal/metrics"
	"github.com/yardbirdsax/twisty/internal/route"
)

// Way represents an OSM highway way with tags and geometry.
type Way struct {
	ID       int64
	Tags     map[string]string
	Geometry []geo.Coord
}

// NewWaysFromSlice creates a new Ways map from a slice of Way structs.
func NewWaysFromSlice(sl []Way) Ways {
	ways := make(Ways, len(sl))
	for _, w := range sl {
		ways[w.ID] = w
	}
	return ways
}

// Ways is a map where the key is the Way ID and the value is the corresponding Way. It's a map to help make lookup faster.
type Ways map[int64]Way

// BoundingBox returns (south, west, north, east) covering all points in all routes,
// expanded by bufferDeg on each side.
func BoundingBox(routes [][]geo.Coord, bufferDeg float64) (south, west, north, east float64) {
	south = math.MaxFloat64
	west = math.MaxFloat64
	north = -math.MaxFloat64
	east = -math.MaxFloat64

	for _, pts := range routes {
		for _, p := range pts {
			if p.Lat < south {
				south = p.Lat
			}
			if p.Lat > north {
				north = p.Lat
			}
			if p.Lon < west {
				west = p.Lon
			}
			if p.Lon > east {
				east = p.Lon
			}
		}
	}

	south -= bufferDeg
	west -= bufferDeg
	north += bufferDeg
	east += bufferDeg
	return
}

// overpassResponse is the top-level JSON returned by Overpass API.
type overpassResponse struct {
	Elements []overpassElement `json:"elements"`
	Remark   string            `json:"remark"`
}

// overpassElement represents a single way element from Overpass.
type overpassElement struct {
	ID       int64               `json:"id"`
	Tags     map[string]string   `json:"tags"`
	Geometry []overpassGeomPoint `json:"geometry"`
}

// overpassGeomPoint is a lat/lon node in the Overpass geometry output.
type overpassGeomPoint struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

var overpassHTTPClient = &http.Client{Timeout: 30 * time.Second, Transport: metrics.Transport("overpass")}

const OverpassBaseURL = "https://overpass-api.de/api/interpreter"

// HighwayFilter is an Overpass regex filter that restricts results to motor-vehicle-relevant
// highway types. This excludes pedestrian and cycle infrastructure (footway, cycleway, path,
// steps, bridleway, track) that can never match a driving route.
//
// NOTE: If new non-disqualifying highway types are added to OSM in the future, they must be
// added to both this filter and the IsDisqualifying allow-list to keep the two in sync.
const HighwayFilter = `["highway"~"^(motorway|motorway_link|trunk|trunk_link|` +
	`primary|primary_link|secondary|secondary_link|` +
	`tertiary|tertiary_link|unclassified|residential|service|living_street)$"]`

// fetchWaysFromURL is the internal implementation, accepting a base URL so tests
// can substitute a local server.
func fetchWaysFromURL(endpoint string, south, west, north, east float64) ([]Way, error) {
	query := fmt.Sprintf(
		`[out:json][timeout:25];way`+HighwayFilter+`(%.6f,%.6f,%.6f,%.6f);out geom;`,
		south, west, north, east,
	)

	body := url.Values{}
	body.Set("data", query)

	resp, err := overpassHTTPClient.Post(
		endpoint,
		"application/x-www-form-urlencoded",
		strings.NewReader(body.Encode()),
	)
	if err != nil {
		return nil, fmt.Errorf("overpass request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("overpass unexpected HTTP status: %d", resp.StatusCode)
	}

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading overpass response: %w", err)
	}

	var oResp overpassResponse
	if err := json.Unmarshal(raw, &oResp); err != nil {
		return nil, fmt.Errorf("parsing overpass response: %w", err)
	}

	return elementsToWays(oResp.Elements), nil
}

// elementsToWays converts a slice of overpassElements into a slice of Ways.
func elementsToWays(elements []overpassElement) []Way {
	ways := make([]Way, 0, len(elements))
	for _, el := range elements {
		geom := make([]geo.Coord, 0, len(el.Geometry))
		for _, pt := range el.Geometry {
			geom = append(geom, geo.Coord{Lat: pt.Lat, Lon: pt.Lon})
		}
		ways = append(ways, Way{
			ID:       el.ID,
			Tags:     el.Tags,
			Geometry: geom,
		})
	}
	return ways
}

// FetchWays queries Overpass for all highway ways within the bounding box.
// endpoint is the Overpass API base URL (use OverpassBaseURL for the public instance).
// Returns (ways, nil) on success, or (nil, error) on any failure.
func FetchWays(endpoint string, south, west, north, east float64) ([]Way, error) {
	return fetchWaysFromURL(endpoint, south, west, north, east)
}

// HighwayTypePenalty returns a penalty factor in [0, 1] based on road classification.
// Penalizes high-speed or limited-access road types that are undesirable for scenic driving.
// 0 = no penalty, 1 = full soft penalty.
func HighwayTypePenalty(tags map[string]string) float64 {
	switch tags["highway"] {
	case "motorway", "motorway_link":
		return 1.0
	case "trunk", "trunk_link":
		return 0.8
	case "primary", "primary_link":
		return 0.4
	}
	return 0.0
}

// LocalBonus returns a bonus factor in [0, 1] for preferred local road types.
// Higher values indicate roads more likely to be scenic and interesting to drive.
// 0 = no bonus, 1 = full bonus.
func LocalBonus(tags map[string]string) float64 {
	switch tags["highway"] {
	case "residential", "living_street":
		return 1.0
	case "tertiary", "tertiary_link":
		return 0.5
	}
	return 0.0
}

// IsDisqualifying returns true if the way's tags indicate the route segment
// should be heavily penalized (private, restricted, or non-motor-vehicle road).
func IsDisqualifying(tags map[string]string) bool {
	switch tags["access"] {
	case "private", "no":
		return true
	}
	switch tags["highway"] {
	case "track", "path", "footway", "cycleway", "bridleway", "steps":
		return true
	}
	switch tags["motor_vehicle"] {
	case "no", "private":
		return true
	}
	return false
}

// PenaltyFactor returns a soft penalty factor in [0, 1] for unpaved or
// low-quality surfaces. 0 = no penalty, 1 = full soft penalty.
func PenaltyFactor(tags map[string]string) float64 {
	surface := tags["surface"]
	switch surface {
	case "unpaved", "gravel", "dirt", "mud", "sand":
		return 1.0
	case "compacted", "fine_gravel":
		return 0.5
	}

	highway := tags["highway"]
	if highway == "unclassified" && surface == "" {
		return 0.25
	}
	if highway == "service" {
		return 0.25
	}
	return 0.0
}

// NearestWay returns the Way whose geometry has a node within maxDist meters
// of point p, or nil if none is found.
func NearestWay(p geo.Coord, ways []Way, maxDist float64) *Way {
	var best *Way
	bestDist := math.MaxFloat64

	for i := range ways {
		for _, node := range ways[i].Geometry {
			d := geo.Haversine(p, node)
			if d < bestDist {
				bestDist = d
				best = &ways[i]
			}
		}
	}

	if bestDist <= maxDist {
		return best
	}
	return nil
}

// ApplyQuality checks each route against the fetched ways and updates
// route.Stats.AdjustedScore. It also prints warnings for heavily disqualified routes.
// If ways is nil (Overpass failed), it prints the fallback warning and returns immediately.
func ApplyQuality(routes []route.Route, ways []Way) {
	if ways == nil {
		return
	}

	const maxDist = 30.0
	const gridCellDeg = 0.01
	grid := BuildSpatialGrid(ways, gridCellDeg)

	for i := range routes {
		pts := routes[i].Points
		if len(pts) < 2 {
			continue
		}

		totalDist := 0.0
		disqualifiedDist := 0.0
		penaltyWeightedDist := 0.0
		highwayPenaltyWeightedDist := 0.0
		localBonusWeightedDist := 0.0

		for j := 0; j < len(pts)-1; j++ {
			segLen := geo.Haversine(pts[j], pts[j+1])
			midpoint := geo.Coord{
				Lat: (pts[j].Lat + pts[j+1].Lat) / 2,
				Lon: (pts[j].Lon + pts[j+1].Lon) / 2,
			}
			totalDist += segLen

			w := grid.NearestWayGrid(midpoint, maxDist)
			if w == nil {
				continue
			}
			if IsDisqualifying(w.Tags) {
				disqualifiedDist += segLen
			}
			penaltyWeightedDist += PenaltyFactor(w.Tags) * segLen
			highwayPenaltyWeightedDist += HighwayTypePenalty(w.Tags) * segLen
			localBonusWeightedDist += LocalBonus(w.Tags) * segLen
		}

		if totalDist == 0 {
			continue
		}

		disqualifiedFraction := disqualifiedDist / totalDist
		penaltyFraction := penaltyWeightedDist / totalDist
		highwayPenaltyFraction := highwayPenaltyWeightedDist / totalDist
		localFraction := localBonusWeightedDist / totalDist

		adjusted := routes[i].Stats.AdjustedScore
		adjusted *= (1 - disqualifiedFraction*0.9)
		adjusted *= (1 - penaltyFraction*0.3)
		adjusted *= (1 - highwayPenaltyFraction*0.6)
		adjusted *= (1 + localFraction*0.4)
		routes[i].Stats.AdjustedScore = adjusted

		if disqualifiedFraction > 0.10 {
			fmt.Printf("WARNING: route %d has %.1f%% disqualifying segments\n", i, disqualifiedFraction*100)
		}
	}
}
