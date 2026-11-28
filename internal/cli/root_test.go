package cli

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yardbirdsax/twisty/internal/quality"
)

func TestScoreFlagSetAddressRequired(t *testing.T) {
	var stderr bytes.Buffer
	cmd := newScoreCmd()
	cmd.SetArgs([]string{})
	cmd.SetErr(&stderr)
	err := cmd.Execute()
	if err == nil {
		t.Fatal("newScoreCmd() expected error when -address is not provided, got nil")
	}
	if !strings.Contains(err.Error(), "-address is required") {
		t.Errorf("newScoreCmd() error = %q, want it to contain \"-address is required\"", err.Error())
	}
}

func TestScoreOutFlagRequired(t *testing.T) {
	var stderr bytes.Buffer
	cmd := newScoreCmd()
	cmd.SetArgs([]string{"--address", "Anywhere"})
	cmd.SetErr(&stderr)
	err := cmd.Execute()
	if err == nil {
		t.Fatal("newScoreCmd() expected error when -out is not provided, got nil")
	}
	if !strings.Contains(err.Error(), "-out is required") {
		t.Errorf("newScoreCmd() error = %q, want it to contain \"-out is required\"", err.Error())
	}
}

func TestScoreRadiusValidation(t *testing.T) {
	tests := []struct {
		name    string
		radius  string
		wantErr bool
	}{
		{"valid radius", "25", false},
		{"min boundary valid", "0.1", false},
		{"max boundary valid", "50", false},
		{"radius large", "51", false},
		{"radius zero", "0", true},
		{"radius negative", "-5", true},
	}

	// Stub Overpass server that returns an empty result immediately.
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"elements":[]}`))
	}))
	defer stub.Close()

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			cmd := newScoreCmd()
			cmd.SetArgs([]string{"--address", "0.0,0.0", "--out", "roads.kml", "--radius", tc.radius, "--overpass-url", stub.URL, "--tile-size", "100"})
			cmd.SetErr(&stderr)
			err := cmd.Execute()
			// Valid radii will fail later (geocoding), but should NOT fail on radius validation.
			// Invalid radii should fail with a radius error.
			if tc.wantErr {
				if err == nil {
					t.Errorf("expected error for radius %s, got nil", tc.radius)
				} else if !strings.Contains(err.Error(), "-radius") {
					t.Errorf("expected radius error for %s, got: %v", tc.radius, err)
				}
			} else {
				if err != nil && strings.Contains(err.Error(), "-radius") {
					t.Errorf("unexpected radius error for %s: %v", tc.radius, err)
				}
			}
		})
	}
}

// TestRunScoreE2EWithSyntheticCache verifies the full score flow produces a KML file
// when synthetic cached tile data is present. Geocoding is bypassed by passing coordinates
// directly (geocode.Resolve short-circuits when the address is "lat,lon").
func TestRunScoreE2EWithSyntheticCache(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	// Pick a stable center and tile parameters.
	const (
		centerLat = 35.0
		centerLon = -82.0
		radius    = 1.0  // km
		tileSize  = 0.05 // degrees
	)

	// Determine which tiles the score command will request for this center.
	tiles := quality.ComputeTiles(centerLat, centerLon, radius, tileSize)
	if len(tiles) == 0 {
		t.Fatal("ComputeTiles returned no tiles")
	}

	// Build a minimal but valid Overpass JSON payload containing a winding road.
	// The way must survive HardFilter (paved secondary, no disqualifying tags).
	syntheticWay := map[string]any{
		"id":   int64(42),
		"tags": map[string]string{"highway": "secondary"},
		"geometry": []map[string]float64{
			{"lat": centerLat, "lon": centerLon},
			{"lat": centerLat + 0.0002, "lon": centerLon + 0.0001},
			{"lat": centerLat + 0.0003, "lon": centerLon - 0.0001},
			{"lat": centerLat + 0.0005, "lon": centerLon + 0.0001},
		},
	}
	payload := map[string]any{
		"elements": []any{syntheticWay},
	}
	rawJSON, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal synthetic tile JSON: %v", err)
	}

	// Write the synthetic JSON to a temp tile cache directory for every tile.
	cacheDir := t.TempDir()
	tileCache := &quality.TileCache{Dir: cacheDir, Precision: 3}
	if err := tileCache.EnsureDir(); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	for _, tile := range tiles {
		if err := tileCache.Write(tile, rawJSON); err != nil {
			t.Fatalf("TileCache.Write tile(%v,%v): %v", tile.South, tile.West, err)
		}
	}

	// Stub Overpass so any unexpected cache miss fails fast instead of hitting the real API.
	overpassStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"elements":[]}`))
	}))
	defer overpassStub.Close()

	// Prepare output KML path.
	outPath := filepath.Join(t.TempDir(), "output.kml")

	// Run score using coordinate address to bypass geocoding.
	var stderr bytes.Buffer
	cmd := newScoreCmd()
	cmd.SetArgs([]string{
		"--address", "35.0,-82.0",
		"--radius", "1",
		"--tile-size", "0.05",
		"--cache-dir", cacheDir,
		"--out", outPath,
		"--no-cache", // skip score cache reads so the pipeline always runs
		"--overpass-url", overpassStub.URL,
	})
	cmd.SetErr(&stderr)
	err = cmd.Execute()
	if err != nil {
		t.Fatalf("score command returned error: %v\nstderr: %s", err, stderr.String())
	}

	// Verify the KML file exists and is non-empty.
	info, err := os.Stat(outPath)
	if err != nil {
		t.Fatalf("KML output file not created: %v", err)
	}
	if info.Size() == 0 {
		t.Fatal("KML output file is empty")
	}

	// Verify it looks like KML.
	contents, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("reading KML output: %v", err)
	}
	if !strings.Contains(string(contents), "<kml") {
		t.Errorf("output file does not contain <kml> element; got: %s", string(contents)[:min(200, len(contents))])
	}
}

// TestRunScore_DefaultSingleColorOutput verifies that without --multi-color, the
// default KML output uses single-color per-road rendering (no shared tier styles).
func TestRunScore_DefaultSingleColorOutput(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	const (
		centerLat = 35.0
		centerLon = -82.0
		radius    = 1.0
		tileSize  = 0.05
	)

	tiles := quality.ComputeTiles(centerLat, centerLon, radius, tileSize)
	if len(tiles) == 0 {
		t.Fatal("ComputeTiles returned no tiles")
	}

	syntheticWay := map[string]any{
		"id":   int64(42),
		"tags": map[string]string{"highway": "secondary"},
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

	// Stub Overpass so any unexpected cache miss fails fast instead of hitting the real API.
	overpassStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"elements":[]}`))
	}))
	defer overpassStub.Close()

	outPath := filepath.Join(t.TempDir(), "output.kml")
	var stderr bytes.Buffer
	// Default — no --multi-color flag
	cmd := newScoreCmd()
	cmd.SetArgs([]string{
		"--address", "35.0,-82.0",
		"--radius", "1",
		"--tile-size", "0.05",
		"--cache-dir", cacheDir,
		"--out", outPath,
		"--no-cache",
		"--overpass-url", overpassStub.URL,
	})
	cmd.SetErr(&stderr)
	err = cmd.Execute()
	if err != nil {
		t.Fatalf("score command returned error: %v\nstderr: %s", err, stderr.String())
	}

	contents, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("reading KML output: %v", err)
	}
	// Single-color output should NOT contain shared tier style definitions like "#tier0"
	// It renders each road with an inline style, not a shared style URL
	if strings.Contains(string(contents), "<styleUrl>#tier") {
		t.Errorf("default output contains tier-based styleUrl; expected single-color rendering")
	}
}

// TestRunScore_MultiColorFlag verifies that --multi-color produces per-segment
// tier-based coloring.
func TestRunScore_MultiColorFlag(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	const (
		centerLat = 35.0
		centerLon = -82.0
		radius    = 1.0
		tileSize  = 0.05
	)

	tiles := quality.ComputeTiles(centerLat, centerLon, radius, tileSize)
	if len(tiles) == 0 {
		t.Fatal("ComputeTiles returned no tiles")
	}

	syntheticWay := map[string]any{
		"id":   int64(42),
		"tags": map[string]string{"highway": "secondary"},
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

	// Stub Overpass so any unexpected cache miss fails fast instead of hitting the real API.
	overpassStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"elements":[]}`))
	}))
	defer overpassStub.Close()

	outPath := filepath.Join(t.TempDir(), "output.kml")
	var stderr bytes.Buffer
	cmd := newScoreCmd()
	cmd.SetArgs([]string{
		"--address", "35.0,-82.0",
		"--radius", "1",
		"--tile-size", "0.05",
		"--cache-dir", cacheDir,
		"--out", outPath,
		"--no-cache",
		"--multi-color",
		"--overpass-url", overpassStub.URL,
	})
	cmd.SetErr(&stderr)
	err = cmd.Execute()
	if err != nil {
		t.Fatalf("score command returned error: %v\nstderr: %s", err, stderr.String())
	}

	contents, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("reading KML output: %v", err)
	}
	// Multi-color output uses shared tier styles
	if !strings.Contains(string(contents), "tier") {
		t.Errorf("--multi-color output does not contain tier style definitions; expected per-segment tier coloring")
	}
}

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

// TestScoreFetchDelayFlagAccepted verifies that --fetch-delay is a recognized flag in the score command.
// Red: the flag doesn't exist so the command returns "unknown flag".
// Green after: a valid duration is accepted and any subsequent error is unrelated to the flag.
func TestScoreFetchDelayFlagAccepted(t *testing.T) {
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"elements":[]}`))
	}))
	defer stub.Close()

	var stderr bytes.Buffer
	cmd := newScoreCmd()
	cmd.SetArgs([]string{
		"--address", "0.0,0.0",
		"--out", t.TempDir() + "/out.kml",
		"--fetch-delay", "500ms",
		"--overpass-url", stub.URL,
		"--tile-size", "100",
	})
	cmd.SetErr(&stderr)
	err := cmd.Execute()
	if err != nil && strings.Contains(err.Error(), "unknown flag") {
		t.Errorf("score command rejected --fetch-delay flag: %v", err)
	}
}

// TestScoreFetchDelayFlagInvalid verifies that an unparseable duration value is rejected.
func TestScoreFetchDelayFlagInvalid(t *testing.T) {
	var stderr bytes.Buffer
	cmd := newScoreCmd()
	cmd.SetArgs([]string{"--address", "0.0,0.0", "--out", "out.kml", "--fetch-delay", "notaduration"})
	cmd.SetErr(&stderr)
	err := cmd.Execute()
	if err == nil {
		t.Fatal("score command expected error for invalid --fetch-delay, got nil")
	}
	// Before implementation the flag is undefined; after implementation the error is about the value.
	// Either way "fetch-delay" must appear in the error.
	if !strings.Contains(err.Error(), "fetch-delay") {
		t.Errorf("score command error = %q, want it to contain \"fetch-delay\"", err.Error())
	}
}

func TestParseDuration(t *testing.T) {
	tests := []struct {
		input   string
		want    time.Duration
		wantErr bool
	}{
		{"90d", 90 * 24 * time.Hour, false},
		{"1d", 24 * time.Hour, false},
		{"6m", 6 * 30 * 24 * time.Hour, false},
		{"1m", 30 * 24 * time.Hour, false},
		{"24h", 24 * time.Hour, false},
		{"30m", 30 * 30 * 24 * time.Hour, false}, // Nm suffix always means months
		{"0d", 0, true},
		{"0m", 0, true},
		{"-1d", 0, true},
		{"", 0, true},
		{"abc", 0, true},
		{"1h30m", 0, true},  // ends in 'm' with non-integer prefix; user likely meant minutes, but 'm' means months
		{"30d30m", 0, true}, // ends in 'm' with non-integer prefix "30d"
	}

	for _, tc := range tests {
		t.Run(tc.input, func(t *testing.T) {
			got, err := parseDuration(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Errorf("parseDuration(%q) expected error, got nil", tc.input)
				}
				return
			}
			if err != nil {
				t.Errorf("parseDuration(%q) unexpected error: %v", tc.input, err)
				return
			}
			if got != tc.want {
				t.Errorf("parseDuration(%q) = %v, want %v", tc.input, got, tc.want)
			}
		})
	}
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

func TestScoreClearCacheFlag(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	// Stub Overpass: return empty result so the pipeline exits quickly.
	overpassStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"elements":[]}`))
	}))
	defer overpassStub.Close()

	// Create a tile cache directory with a dummy file.
	cacheDir := t.TempDir()
	tileCache := &quality.TileCache{Dir: cacheDir, Precision: 3}
	if err := tileCache.EnsureDir(); err != nil {
		t.Fatalf("EnsureDir tile cache: %v", err)
	}
	dummyTileFile := filepath.Join(cacheDir, "dummy_tile.json")
	if err := os.WriteFile(dummyTileFile, []byte(`{"elements":[]}`), 0o644); err != nil {
		t.Fatalf("writing dummy tile file: %v", err)
	}

	// Create the score cache directory with a dummy file.
	scoreCacheDir := filepath.Join(filepath.Dir(cacheDir), "scores")
	if err := os.MkdirAll(scoreCacheDir, 0o755); err != nil {
		t.Fatalf("MkdirAll score cache: %v", err)
	}
	dummyScoreFile := filepath.Join(scoreCacheDir, "dummy_score.json")
	if err := os.WriteFile(dummyScoreFile, []byte(`{}`), 0o644); err != nil {
		t.Fatalf("writing dummy score file: %v", err)
	}

	outPath := filepath.Join(t.TempDir(), "output.kml")
	var stderr bytes.Buffer
	err := execScore(execScoreParams{
		address:     "35.0,-82.0",
		radius:      1.0,
		tileSize:    0.05,
		cacheDir:    cacheDir,
		outPath:     outPath,
		clearCache:  true,
		overpassURL: overpassStub.URL,
		stderr:      &stderr,
	})
	if err != nil {
		t.Fatalf("execScore returned error: %v\nstderr: %s", err, stderr.String())
	}

	// Both cache directories must be empty (ClearAll removes and recreates them).
	tileEntries, err := os.ReadDir(cacheDir)
	if err != nil {
		t.Fatalf("reading tile cache dir after clear: %v", err)
	}
	// Only score cache files may remain; tile cache must be empty of the dummy file.
	for _, e := range tileEntries {
		if e.Name() == "dummy_tile.json" {
			t.Errorf("tile cache still contains dummy_tile.json after --clear-cache")
		}
	}

	scoreEntries, err := os.ReadDir(scoreCacheDir)
	if err != nil {
		t.Fatalf("reading score cache dir after clear: %v", err)
	}
	for _, e := range scoreEntries {
		if e.Name() == "dummy_score.json" {
			t.Errorf("score cache still contains dummy_score.json after --clear-cache")
		}
	}

	// Verify confirmation messages were printed to stderr.
	stderrStr := stderr.String()
	if !strings.Contains(stderrStr, "Tile cache cleared.") {
		t.Errorf("stderr missing 'Tile cache cleared.'; got: %s", stderrStr)
	}
	if !strings.Contains(stderrStr, "Score cache cleared.") {
		t.Errorf("stderr missing 'Score cache cleared.'; got: %s", stderrStr)
	}
}
