package cli

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yardbirdsax/twisty/internal/quality"
)

func TestTileSetDifference(t *testing.T) {
	makeTile := func(south, west float64) quality.Tile {
		return quality.Tile{South: south, West: west, North: south + 0.1, East: west + 0.1}
	}

	t.Run("identical sets produce empty difference", func(t *testing.T) {
		tiles := []quality.Tile{
			makeTile(35.0, -82.0),
			makeTile(35.1, -82.0),
		}
		diff := tileSetDifference(tiles, tiles)
		if len(diff) != 0 {
			t.Errorf("expected empty diff, got %d tiles", len(diff))
		}
	})

	t.Run("expanded set has 4 tiles, existing has 2, diff returns 2 new ones", func(t *testing.T) {
		existing := []quality.Tile{
			makeTile(35.0, -82.0),
			makeTile(35.1, -82.0),
		}
		expanded := []quality.Tile{
			makeTile(35.0, -82.0),
			makeTile(35.1, -82.0),
			makeTile(35.0, -82.1),
			makeTile(35.1, -82.1),
		}
		diff := tileSetDifference(expanded, existing)
		if len(diff) != 2 {
			t.Errorf("expected 2 new tiles, got %d", len(diff))
		}
		// Verify the new tiles are the ones not in existing.
		for _, d := range diff {
			key := tileKey(d)
			for _, e := range existing {
				if tileKey(e) == key {
					t.Errorf("diff contains tile that was in existing: %v", d)
				}
			}
		}
	})
}

// encodeP6Polyline encodes lat/lon pairs using Google Polyline format at precision 6.
// Mirrors the algorithm in route/valhalla_test.go for use in main package tests.
func encodeP6Polyline(coords [][2]float64) string {
	encode := func(v int) string {
		v <<= 1
		if v < 0 {
			v = ^v
		}
		var result []byte
		for v >= 0x20 {
			result = append(result, byte((0x20|(v&0x1F))+63))
			v >>= 5
		}
		result = append(result, byte(v+63))
		return string(result)
	}
	prevLat, prevLon := 0, 0
	var sb strings.Builder
	for _, c := range coords {
		lat := int(math.Round(c[0] * 1e6))
		lon := int(math.Round(c[1] * 1e6))
		sb.WriteString(encode(lat - prevLat))
		sb.WriteString(encode(lon - prevLon))
		prevLat = lat
		prevLon = lon
	}
	return sb.String()
}

// TestRunRandomE2EWithSyntheticCache verifies the full random flow produces a GPX file
// when synthetic cached tile data is present. Geocoding is bypassed by passing coordinates.
// Overpass and Valhalla are both stubbed with httptest servers.
func TestRunRandomE2EWithSyntheticCache(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	const (
		centerLat = 35.0
		centerLon = -82.0
		radius    = 1.0
		tileSize  = 0.05
	)

	// Build synthetic tile data with a winding road that will survive scoring.
	tiles := quality.ComputeTiles(centerLat, centerLon, radius, tileSize)
	if len(tiles) == 0 {
		t.Fatal("ComputeTiles returned no tiles")
	}

	syntheticWay := map[string]any{
		"id":   int64(42),
		"tags": map[string]string{"highway": "secondary", "name": "Test Road"},
		"geometry": []map[string]float64{
			{"lat": centerLat, "lon": centerLon},
			{"lat": centerLat + 0.0002, "lon": centerLon + 0.0001},
			{"lat": centerLat + 0.0003, "lon": centerLon - 0.0001},
			{"lat": centerLat + 0.0005, "lon": centerLon + 0.0001},
		},
	}
	payload := map[string]any{"elements": []any{syntheticWay}}
	rawJSON, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal synthetic tile JSON: %v", err)
	}

	// Stub Overpass: always returns the synthetic tile data.
	overpassStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write(rawJSON)
	}))
	defer overpassStub.Close()

	// Pre-populate the tile cache so the scoring phase finds data immediately.
	cacheDir := t.TempDir()
	tileCache := &quality.TileCache{Dir: cacheDir, Precision: 3}
	if err := tileCache.EnsureDir(); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	for _, tile := range tiles {
		if err := tileCache.Write(tile, rawJSON); err != nil {
			t.Fatalf("TileCache.Write: %v", err)
		}
	}

	// Stub Valhalla: returns a 2-leg loop route with duration=3600s (within 1h ±15/5 min window).
	// Each leg uses a simple 2-point p6 polyline.
	leg1Shape := encodeP6Polyline([][2]float64{
		{centerLat, centerLon},
		{centerLat + 0.001, centerLon + 0.001},
	})
	leg2Shape := encodeP6Polyline([][2]float64{
		{centerLat + 0.001, centerLon + 0.001},
		{centerLat, centerLon},
	})
	valhallaResp := map[string]any{
		"trip": map[string]any{
			"summary": map[string]any{"time": 3600.0, "length": 100.0},
			"legs": []any{
				map[string]any{
					"shape":   leg1Shape,
					"summary": map[string]any{"time": 1800.0, "length": 50.0},
				},
				map[string]any{
					"shape":   leg2Shape,
					"summary": map[string]any{"time": 1800.0, "length": 50.0},
				},
			},
		},
	}
	valhallaJSON, err := json.Marshal(valhallaResp)
	if err != nil {
		t.Fatalf("marshal Valhalla response: %v", err)
	}
	valhallaStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write(valhallaJSON)
	}))
	defer valhallaStub.Close()

	outPath := filepath.Join(t.TempDir(), "route.gpx")

	cmd := newRandomCmd()
	cmd.SetArgs([]string{
		"--start", "35.0,-82.0",
		"--time", "1h",
		"--waypoints", "1",
		"--max-attempts", "1",
		"--cache-dir", cacheDir,
		"--tile-size", "0.1",
		"--overpass-url", overpassStub.URL,
		"--valhalla-url", valhallaStub.URL,
		"--out", outPath,
		"--no-cache",
	})
	err = cmd.Execute()
	if err != nil {
		t.Fatalf("random command returned error: %v", err)
	}

	// Verify GPX file was created and is non-empty.
	info, err := os.Stat(outPath)
	if err != nil {
		t.Fatalf("GPX output file not created: %v", err)
	}
	if info.Size() == 0 {
		t.Fatal("GPX output file is empty")
	}

	// Verify it looks like a GPX file.
	contents, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("reading GPX output: %v", err)
	}
	if !strings.Contains(string(contents), "<gpx") {
		t.Errorf("output does not contain <gpx> element; got: %s", string(contents)[:min(200, len(contents))])
	}

	// Verify tile cache exists at --cache-dir.
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		t.Fatalf("reading cache dir: %v", err)
	}
	if len(entries) == 0 {
		t.Error("tile cache directory is empty; expected tile files")
	}

	// Verify score cache was created at sibling scores/ directory.
	scoreCacheDir := filepath.Join(filepath.Dir(cacheDir), "scores")
	if _, err := os.Stat(scoreCacheDir); err != nil {
		t.Errorf("score cache directory not created at %s: %v", scoreCacheDir, err)
	}
}
