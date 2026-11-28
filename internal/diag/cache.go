// Package diag provides reusable diagnostic functions for tracing roads
// through the twisty scoring pipeline, plus the runtime diagnostics (request
// logging, pprof, CPU stats) and map server used by the twisty CLI.
package diag

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/yardbirdsax/twisty/internal/geo"
	"github.com/yardbirdsax/twisty/internal/quality"
)

// CacheConfig holds paths to the Overpass and score cache directories.
type CacheConfig struct {
	OverpassDir string
	ScoreDir    string
	Precision   int // tile coordinate decimal places (default 3)
}

// DefaultCacheConfig returns a CacheConfig pointing to ~/.twisty/cache/.
func DefaultCacheConfig() CacheConfig {
	home, _ := os.UserHomeDir()
	base := filepath.Join(home, ".twisty", "cache")
	return CacheConfig{
		OverpassDir: filepath.Join(base, "overpass"),
		ScoreDir:    filepath.Join(base, "scores"),
		Precision:   3,
	}
}

func (c CacheConfig) precision() int {
	if c.Precision == 0 {
		return 3
	}
	return c.Precision
}

func (c CacheConfig) tileCache() *quality.TileCache {
	return &quality.TileCache{Dir: c.OverpassDir, Precision: c.precision()}
}

func (c CacheConfig) scoreCache() *quality.ScoreCache {
	return &quality.ScoreCache{Dir: c.ScoreDir, Precision: c.precision()}
}

// BBox is a geographic bounding box.
type BBox struct {
	South, West, North, East float64
}

// TileCoverageResult holds the outcome of a tile-coverage check.
type TileCoverageResult struct {
	Tiles   []quality.Tile
	Present []quality.Tile
	Missing []quality.Tile
}

// TileCoverage checks which tiles from a computed tile grid exist in the
// Overpass cache. Returns lists of present and missing tiles.
func TileCoverage(centerLat, centerLon, radiusKm, tileSizeDeg float64, cfg CacheConfig) TileCoverageResult {
	tiles := quality.ComputeTiles(centerLat, centerLon, radiusKm, tileSizeDeg)
	tc := cfg.tileCache()
	result := TileCoverageResult{Tiles: tiles}
	for _, t := range tiles {
		if tc.Has(t) {
			result.Present = append(result.Present, t)
		} else {
			result.Missing = append(result.Missing, t)
		}
	}
	return result
}

// BBoxForCoords computes the bounding box for a set of lat/lon points with an
// optional buffer (in degrees) applied to each edge.
func BBoxForCoords(coords []geo.Coord, bufferDeg float64) BBox {
	if len(coords) == 0 {
		return BBox{}
	}
	bb := BBox{
		South: math.MaxFloat64,
		West:  math.MaxFloat64,
		North: -math.MaxFloat64,
		East:  -math.MaxFloat64,
	}
	for _, c := range coords {
		if c.Lat < bb.South {
			bb.South = c.Lat
		}
		if c.Lat > bb.North {
			bb.North = c.Lat
		}
		if c.Lon < bb.West {
			bb.West = c.Lon
		}
		if c.Lon > bb.East {
			bb.East = c.Lon
		}
	}
	bb.South -= bufferDeg
	bb.West -= bufferDeg
	bb.North += bufferDeg
	bb.East += bufferDeg
	return bb
}

// TilesForBBox returns the tiles that cover a given bounding box.
// tileSizeDeg is the edge length of each tile in degrees.
func TilesForBBox(bbox BBox, tileSizeDeg float64) []quality.Tile {
	snap := func(coord float64) float64 {
		return math.Floor(coord/tileSizeDeg) * tileSizeDeg
	}
	var tiles []quality.Tile
	for s := snap(bbox.South); s < bbox.North; s += tileSizeDeg {
		for w := snap(bbox.West); w < bbox.East; w += tileSizeDeg {
			tiles = append(tiles, quality.Tile{
				South: s,
				West:  w,
				North: s + tileSizeDeg,
				East:  w + tileSizeDeg,
			})
		}
	}
	return tiles
}

// AllCachedTiles returns every tile present in the Overpass cache directory.
// It parses tile filenames to reconstruct the Tile coordinates.
func AllCachedTiles(cfg CacheConfig) ([]quality.Tile, error) {
	entries, err := os.ReadDir(cfg.OverpassDir)
	if err != nil {
		return nil, fmt.Errorf("reading cache dir: %w", err)
	}
	var tiles []quality.Tile
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".json")
		// Format: tile_<south>_<west>
		// We can't use fmt.Sscanf because %f greedily consumes the underscore
		// separator. Split manually instead.
		rest := strings.TrimPrefix(name, "tile_")
		if rest == name {
			continue // didn't have "tile_" prefix
		}
		south, west, ok := parseTwoFloats(rest)
		if !ok {
			continue
		}
		tiles = append(tiles, quality.Tile{
			South: south,
			West:  west,
			North: south + 0.05, // default tile size
			East:  west + 0.05,
		})
	}
	return tiles, nil
}

// parseTwoFloats splits a string like "40.700_-76.300" at the underscore
// separating two float values. The second value may be negative, so we find
// the split point by looking for "_" followed by a digit or minus sign after
// the first character.
func parseTwoFloats(s string) (a, b float64, ok bool) {
	// Find the split underscore. The first float ends at the first "_" that
	// is followed by a digit or '-'. We skip index 0 since the first float
	// itself might start with '-'.
	splitIdx := -1
	for i := 1; i < len(s)-1; i++ {
		if s[i] == '_' {
			splitIdx = i
			break
		}
	}
	if splitIdx < 0 {
		return 0, 0, false
	}
	_, err1 := fmt.Sscan(s[:splitIdx], &a)
	_, err2 := fmt.Sscan(s[splitIdx+1:], &b)
	return a, b, err1 == nil && err2 == nil
}

// WayTileLocation records which tile a specific way ID was found in.
type WayTileLocation struct {
	WayID int64
	Tile  quality.Tile
	Found bool
}

// LocateWaysInCache looks up each way ID in the Overpass cache across the
// given tiles. Returns one entry per way ID indicating whether it was found
// and in which tile. This is useful for answering "does this way exist in the
// cache for a given tile grid?"
func LocateWaysInCache(wayIDs []int64, tiles []quality.Tile, cfg CacheConfig) ([]WayTileLocation, error) {
	tc := cfg.tileCache()

	// Build a set of target IDs.
	wanted := make(map[int64]bool, len(wayIDs))
	for _, id := range wayIDs {
		wanted[id] = true
	}

	found := make(map[int64]quality.Tile)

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
			if wanted[w.ID] {
				if _, already := found[w.ID]; !already {
					found[w.ID] = tile
				}
			}
		}
		// Early exit if all found.
		if len(found) == len(wanted) {
			break
		}
	}

	results := make([]WayTileLocation, len(wayIDs))
	for i, id := range wayIDs {
		tile, ok := found[id]
		results[i] = WayTileLocation{WayID: id, Tile: tile, Found: ok}
	}
	return results, nil
}
