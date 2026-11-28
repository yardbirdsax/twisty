package cli

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/yardbirdsax/twisty/internal/diag"
	"github.com/yardbirdsax/twisty/quality"
)

// captureLogs routes the default slog logger to a buffer for the duration of
// the test.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// serverWithCachedTile returns a buildServer whose cache holds one tile with a
// single hairpin road, so scoring has real segments to work through.
func serverWithCachedTile(t *testing.T) *buildServer {
	t.Helper()
	cacheDir := t.TempDir()
	tile := quality.Tile{South: 40.0, West: -76.0, North: 40.1, East: -75.9}
	tileData := []byte(`{"elements":[{"id":1,"tags":{"highway":"primary"},"geometry":[{"lat":40.010,"lon":-75.990},{"lat":40.011,"lon":-75.989},{"lat":40.012,"lon":-75.989},{"lat":40.011,"lon":-75.988},{"lat":40.010,"lon":-75.988}]}]}`)
	cache := &quality.TileCache{Dir: cacheDir, Precision: 3}
	if err := cache.EnsureDir(); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	if err := cache.Write(tile, tileData); err != nil {
		t.Fatalf("cache.Write: %v", err)
	}
	return &buildServer{tileSize: 0.1, cacheDir: cacheDir}
}

// logLine returns the first line of out containing msg=<msg>.
func logLine(t *testing.T, out, msg string) string {
	t.Helper()
	for l := range strings.SplitSeq(out, "\n") {
		if strings.Contains(l, `msg="`+msg+`"`) {
			return l
		}
	}
	t.Fatalf("no %q line in:\n%s", msg, out)
	return ""
}

func TestScoreStats_shareRequestIDWithCompletionLine(t *testing.T) {
	logs := captureLogs(t)
	srv := serverWithCachedTile(t)
	req := httptest.NewRequest("POST", "/api/score", strings.NewReader(`{"points":[[40.010,-75.990],[40.012,-75.988]]}`))

	diag.LoggingMiddleware(http.HandlerFunc(srv.handleScore)).ServeHTTP(httptest.NewRecorder(), req)

	statsID := intField(t, logLine(t, logs.String(), "score stats"), "id")
	doneID := intField(t, logLine(t, logs.String(), "http done"), "id")
	if statsID != doneID {
		t.Errorf("score stats id=%d must match http done id=%d so the two lines can be joined", statsID, doneID)
	}
}

func TestHandleViewportScore_logsWorkDone(t *testing.T) {
	logs := captureLogs(t)
	srv := serverWithCachedTile(t)
	req := httptest.NewRequest("POST", "/api/score/viewport", strings.NewReader(`{"west":-75.99,"south":40.05,"east":-75.98,"north":40.06}`))

	srv.handleViewportScore(httptest.NewRecorder(), req)

	line := logLine(t, logs.String(), "viewport score stats")
	if intField(t, line, "segments_checked") == 0 {
		t.Errorf("expected segments_checked > 0, got: %s", line)
	}
	for _, want := range []string{"tiles=", "cached_tiles=", "score_ms=", "client_gone=false"} {
		if !strings.Contains(line, want) {
			t.Errorf("expected %q in %s", want, line)
		}
	}
}

func TestHandleScore_logsWorkDone(t *testing.T) {
	logs := captureLogs(t)
	srv := serverWithCachedTile(t)
	req := httptest.NewRequest("POST", "/api/score", strings.NewReader(`{"points":[[40.010,-75.990],[40.012,-75.988]]}`))

	srv.handleScore(httptest.NewRecorder(), req)

	out := logs.String()
	if !strings.Contains(out, `msg="score stats"`) {
		t.Fatalf("expected a score stats line, got:\n%s", out)
	}
	for _, want := range []string{"points=2", "tiles=1", "cached_tiles=1", "points_hash=", "ensure_ms=", "score_ms=", "client_gone=false"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected score stats to contain %q, got:\n%s", want, out)
		}
	}
	checked := intField(t, out, "segments_checked")
	matched := intField(t, out, "segments_matched")
	if checked == 0 {
		t.Errorf("expected segments_checked > 0, got %d", checked)
	}
	if matched == 0 || matched > checked {
		t.Errorf("expected 0 < segments_matched <= segments_checked, got matched=%d checked=%d", matched, checked)
	}
}

// intField extracts key=<int> from a slog text line.
func intField(t *testing.T, line, key string) int {
	t.Helper()
	m := regexp.MustCompile(key + `=(\d+)`).FindStringSubmatch(line)
	if m == nil {
		t.Fatalf("field %q not found in:\n%s", key, line)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatalf("field %q: %v", key, err)
	}
	return n
}

func TestBuildCmd_pprofIsOnByDefaultAndOnLoopback(t *testing.T) {
	f := newBuildCmd().Flags().Lookup("pprof-addr")
	if f == nil {
		t.Fatal("expected a --pprof-addr flag on build")
	}
	if f.DefValue == "" || f.DefValue == "off" {
		t.Errorf("pprof must be on by default, got default %q", f.DefValue)
	}
	if err := diag.RequireLoopback(f.DefValue); err != nil {
		t.Errorf("default pprof address must be loopback: %v", err)
	}
}
