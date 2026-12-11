package quality

import (
	"math"
	"net/http"
	"time"

	"github.com/yardbirdsax/twisty/internal/geo"
	"github.com/yardbirdsax/twisty/internal/metrics"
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
