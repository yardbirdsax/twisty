package diag

import (
	"fmt"
	"strings"

	"github.com/yardbirdsax/twisty/internal/geo"
	"github.com/yardbirdsax/twisty/internal/quality"
)

// WayMatch is a way found in the Overpass tile cache together with the tile it
// was read from.
type WayMatch struct {
	Way  quality.Way
	Tile quality.Tile
}

// FindWaysInOverpassCache searches the Overpass tile cache for ways matching a
// predicate. Each tile is parsed independently; the same way may appear more
// than once if it spans multiple tiles.
func FindWaysInOverpassCache(tiles []quality.Tile, cfg CacheConfig, match func(quality.Way) bool) ([]WayMatch, error) {
	tc := cfg.tileCache()
	var matches []WayMatch
	for _, tile := range tiles {
		if !tc.Has(tile) {
			continue
		}
		data, err := tc.Read(tile)
		if err != nil {
			return nil, fmt.Errorf("reading tile %.3f,%.3f: %w", tile.South, tile.West, err)
		}
		ways, err := quality.ParseTileData(data)
		if err != nil {
			return nil, fmt.Errorf("parsing tile %.3f,%.3f: %w", tile.South, tile.West, err)
		}
		for _, w := range ways {
			if match(w) {
				matches = append(matches, WayMatch{Way: w, Tile: tile})
			}
		}
	}
	return matches, nil
}

// ScoredWayMatch is a scored way found in the score cache together with the
// tile it was read from.
type ScoredWayMatch struct {
	Way  quality.ScoredWay
	Tile quality.Tile
}

// FindWaysInScoreCache searches the score cache for scored ways matching a
// predicate. It reads the raw tile data to validate the score cache entry's
// hash before returning results.
func FindWaysInScoreCache(tiles []quality.Tile, cfg CacheConfig, match func(quality.ScoredWay) bool) ([]ScoredWayMatch, error) {
	tc := cfg.tileCache()
	sc := cfg.scoreCache()
	var matches []ScoredWayMatch
	for _, tile := range tiles {
		if !tc.Has(tile) {
			continue
		}
		rawData, err := tc.Read(tile)
		if err != nil {
			return nil, fmt.Errorf("reading raw tile %.3f,%.3f: %w", tile.South, tile.West, err)
		}
		scoredWays, hit := sc.Read(tile, rawData)
		if !hit {
			continue
		}
		for _, sw := range scoredWays {
			if match(sw) {
				matches = append(matches, ScoredWayMatch{Way: sw, Tile: tile})
			}
		}
	}
	return matches, nil
}

// WayMatchesRef returns a predicate that matches ways whose "ref" tag contains
// the given string (case-sensitive).
func WayMatchesRef(ref string) func(quality.Way) bool {
	return func(w quality.Way) bool {
		return strings.Contains(w.Tags["ref"], ref)
	}
}

// ScoredWayMatchesRef returns a predicate that matches scored ways whose "ref"
// tag contains the given string (case-sensitive).
func ScoredWayMatchesRef(ref string) func(quality.ScoredWay) bool {
	return func(w quality.ScoredWay) bool {
		return strings.Contains(w.Tags["ref"], ref)
	}
}

// WayGeoBounds returns the lat/lon bounding box of a way's geometry nodes.
func WayGeoBounds(w quality.Way) BBox {
	coords := make([]geo.Coord, len(w.Geometry))
	copy(coords, w.Geometry)
	return BBoxForCoords(coords, 0)
}

// ScoredWayGeoBounds returns the lat/lon bounding box of a scored way's
// segment endpoints.
func ScoredWayGeoBounds(w quality.ScoredWay) BBox {
	var coords []geo.Coord
	for _, seg := range w.Segments {
		coords = append(coords, seg.Start, seg.End)
	}
	return BBoxForCoords(coords, 0)
}

// CoordInBBox returns true if the coordinate falls within the bounding box
// (inclusive on all four edges).
func CoordInBBox(c geo.Coord, bb BBox) bool {
	return c.Lat >= bb.South && c.Lat <= bb.North &&
		c.Lon >= bb.West && c.Lon <= bb.East
}

// WayIntersectsBBox returns a predicate that matches ways with at least one
// geometry node inside the bounding box.
func WayIntersectsBBox(bb BBox) func(quality.Way) bool {
	return func(w quality.Way) bool {
		for _, node := range w.Geometry {
			if CoordInBBox(node, bb) {
				return true
			}
		}
		return false
	}
}

// ScoredWayIntersectsBBox returns a predicate that matches scored ways with at
// least one segment endpoint inside the bounding box.
func ScoredWayIntersectsBBox(bb BBox) func(quality.ScoredWay) bool {
	return func(w quality.ScoredWay) bool {
		for _, seg := range w.Segments {
			if CoordInBBox(seg.Start, bb) || CoordInBBox(seg.End, bb) {
				return true
			}
		}
		return false
	}
}

// matchesNameOrRef returns true if the tags map has a "name" or "ref" value
// that equals (case-sensitive) the given key.
func matchesNameOrRef(tags map[string]string, key string) bool {
	return tags["name"] == key || tags["ref"] == key
}

// DeduplicateWayMatches returns a deduplicated slice of WayMatch, keeping the
// first occurrence of each Way ID. Ways with ID 0 are never deduplicated.
func DeduplicateWayMatches(matches []WayMatch) []WayMatch {
	seen := make(map[int64]bool)
	var result []WayMatch
	for _, m := range matches {
		if m.Way.ID == 0 {
			result = append(result, m)
			continue
		}
		if !seen[m.Way.ID] {
			seen[m.Way.ID] = true
			result = append(result, m)
		}
	}
	return result
}
