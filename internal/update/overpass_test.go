package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yardbirdsax/twisty/internal/progress"
)

// recordingDownloadProgress records calls to each progress.DownloadProgress method in order.
type recordingDownloadProgress struct {
	calls []string
}

func (r *recordingDownloadProgress) StartFile(name string, fileIndex int, totalFiles int, totalBytes int64) progress.FileDownloadProgress {
	r.calls = append(r.calls, "StartFile")
	return r
}
func (r *recordingDownloadProgress) BytesDownloaded(n int64) {
	r.calls = append(r.calls, "BytesDownloaded")
}
func (r *recordingDownloadProgress) FileComplete() {
	r.calls = append(r.calls, "FileComplete")
}
func (r *recordingDownloadProgress) Done() {
	r.calls = append(r.calls, "Done")
}

func TestDownloadPBF_CallsProgressInOrder(t *testing.T) {
	const body = "fake pbf content"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(body))
	}))
	defer srv.Close()

	dir := t.TempDir()
	destPath := filepath.Join(dir, "test.osm.pbf")

	rec := &recordingDownloadProgress{}
	fp := rec.StartFile(destPath, 0, 1, int64(len(body)))
	if err := downloadPBF(srv.URL+"/test.osm.pbf", destPath, fp); err != nil {
		t.Fatalf("downloadPBF returned error: %v", err)
	}

	if _, err := os.Stat(destPath); err != nil {
		t.Fatalf("dest file not created: %v", err)
	}

	// calls[0] is "StartFile" from our explicit call above.
	// Remaining: BytesDownloaded..., FileComplete.
	if len(rec.calls) < 3 {
		t.Fatalf("expected at least 3 calls, got %d: %v", len(rec.calls), rec.calls)
	}
	last := rec.calls[len(rec.calls)-1]
	if last != "FileComplete" {
		t.Errorf("last call should be FileComplete, got %q", last)
	}
	for i := 1; i < len(rec.calls)-1; i++ {
		if rec.calls[i] != "BytesDownloaded" {
			t.Errorf("call[%d] should be BytesDownloaded, got %q", i, rec.calls[i])
		}
	}
}

func TestDownloadPBF_ReturnsError_WhenServerReturnsNonOK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	dir := t.TempDir()
	destPath := filepath.Join(dir, "test.osm.pbf")
	fp := progress.NoopDownloadProgress{}.StartFile(destPath, 0, 1, -1)

	err := downloadPBF(srv.URL+"/test.osm.pbf", destPath, fp)
	if err == nil {
		t.Fatal("expected error for non-200 response, got nil")
	}
}

func TestDownloadPBF_ReturnsError_WhenURLUnreachable(t *testing.T) {
	dir := t.TempDir()
	destPath := filepath.Join(dir, "test.osm.pbf")
	fp := progress.NoopDownloadProgress{}.StartFile(destPath, 0, 1, -1)

	err := downloadPBF("http://127.0.0.1:1/test.osm.pbf", destPath, fp)
	if err == nil {
		t.Fatal("expected error for unreachable URL, got nil")
	}
}

func TestDockerCmdStreaming_Success(t *testing.T) {
	err := dockerCmdStreaming("echo", "hello")
	if err != nil {
		t.Fatalf("dockerCmdStreaming returned error for valid command: %v", err)
	}
}

func TestDockerCmdStreaming_Failure(t *testing.T) {
	err := dockerCmdStreaming("false")
	if err == nil {
		t.Fatal("dockerCmdStreaming should return error for failing command")
	}
}

func TestOverpassImageBuildArgs(t *testing.T) {
	args := overpassImageBuildArgs("/tmp/overpass-src")

	// Must include -t to tag the image.
	if !slices.Contains(args, overpassImage) {
		t.Errorf("args missing image tag %q\ngot: %v", overpassImage, args)
	}

	// Must include the build context directory.
	lastArg := args[len(args)-1]
	if lastArg != "/tmp/overpass-src" {
		t.Errorf("expected build context %q as last arg, got %q", "/tmp/overpass-src", lastArg)
	}

	// On ARM64, must include --platform linux/arm64.
	if runtime.GOARCH == "arm64" {
		if !slices.Contains(args, "linux/arm64") {
			t.Errorf("on arm64 host, args should include platform linux/arm64\ngot: %v", args)
		}
	}
}

func TestOverpassDockerRunArgs(t *testing.T) {
	args := overpassDockerRunArgs(8080, "/abs/data/db", "/abs/data/merged.osm.bz2", 0)

	// Verify the BZ2 file is mounted at /data/planet.osm.bz2 (not /db/, which is a separate mount).
	if !slices.Contains(args, "/abs/data/merged.osm.bz2:/data/planet.osm.bz2:ro") {
		t.Errorf("args missing BZ2 volume mount\ngot: %v", args)
	}

	// Verify essential env vars are present.
	for _, want := range []string{
		"OVERPASS_MODE=init",
		"OVERPASS_USE_AREAS=false",
		"OVERPASS_COMPRESSION=no",
		"OVERPASS_PLANET_URL=file:///data/planet.osm.bz2",
	} {
		if !slices.Contains(args, want) {
			t.Errorf("args missing %q\ngot: %v", want, args)
		}
	}

	// Verify restart policy.
	if !slices.Contains(args, "unless-stopped") {
		t.Errorf("args missing --restart unless-stopped\ngot: %v", args)
	}

	// Verify port mapping.
	if !slices.Contains(args, "8080:80") {
		t.Errorf("args missing port mapping 8080:80\ngot: %v", args)
	}

	// Verify the container image is the overpass image (not a separate osmium image).
	lastArg := args[len(args)-1]
	if lastArg != overpassImage {
		t.Errorf("expected image %q, got %q", overpassImage, lastArg)
	}
}

func TestMergeRegions(t *testing.T) {
	tests := []struct {
		name     string
		existing []string
		add      []string
		want     []string
	}{
		{
			name:     "disjoint sets are unioned",
			existing: []string{"north-america/us/pennsylvania"},
			add:      []string{"north-america/us/georgia"},
			want:     []string{"north-america/us/georgia", "north-america/us/pennsylvania"},
		},
		{
			name:     "duplicate regions are deduplicated",
			existing: []string{"north-america/us/pennsylvania"},
			add:      []string{"north-america/us/pennsylvania"},
			want:     []string{"north-america/us/pennsylvania"},
		},
		{
			name:     "empty existing set",
			existing: nil,
			add:      []string{"north-america/us/pennsylvania", "north-america/us/georgia"},
			want:     []string{"north-america/us/georgia", "north-america/us/pennsylvania"},
		},
		{
			name:     "result is always sorted",
			existing: []string{"north-america/us/pennsylvania"},
			add:      []string{"north-america/us/alabama", "north-america/us/georgia"},
			want:     []string{"north-america/us/alabama", "north-america/us/georgia", "north-america/us/pennsylvania"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mergeRegions(tt.existing, tt.add)
			if !slices.Equal(got, tt.want) {
				t.Errorf("mergeRegions(%v, %v) = %v, want %v", tt.existing, tt.add, got, tt.want)
			}
		})
	}
}

func TestProbeOverpass_ReturnsTrue_WhenAPIReturnsOK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"elements":[]}`))
	}))
	defer srv.Close()

	if !probeOverpass(srv.URL) {
		t.Error("probeOverpass returned false for healthy server")
	}
}

func TestProbeOverpass_ReturnsFalse_WhenAPIReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	if probeOverpass(srv.URL) {
		t.Error("probeOverpass returned true for unhealthy server")
	}
}

func TestProbeOverpass_ReturnsFalse_WhenServerUnreachable(t *testing.T) {
	if probeOverpass("http://127.0.0.1:1") {
		t.Error("probeOverpass returned true for unreachable server")
	}
}

func TestWaitForOverpass_ReturnsNil_WhenAPIBecomesReady(t *testing.T) {
	var ready atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ready.Load() {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"elements":[]}`))
		} else {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()

	// Simulate the API becoming ready after a short delay.
	go func() {
		time.Sleep(200 * time.Millisecond)
		ready.Store(true)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err := waitForOverpass(ctx, srv.URL)
	if err != nil {
		t.Fatalf("waitForOverpass returned error: %v", err)
	}
}

func TestWaitForOverpass_ReturnsError_WhenContextCanceled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	err := waitForOverpass(ctx, srv.URL)
	if err == nil {
		t.Fatal("waitForOverpass should return error when context times out")
	}
}

func TestResolveOverpassDataDir_DefaultsToHomeDotTwistyOverpass(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("os.UserHomeDir: %v", err)
	}
	want := filepath.Join(home, ".twisty", "overpass")
	got := resolveOverpassDataDir("")
	if got != want {
		t.Errorf("resolveOverpassDataDir(\"\") = %q, want %q", got, want)
	}
}

func TestResolveOverpassDataDir_PassthroughWhenExplicit(t *testing.T) {
	got := resolveOverpassDataDir("/custom/path")
	if got != "/custom/path" {
		t.Errorf("resolveOverpassDataDir(\"/custom/path\") = %q, want %q", "/custom/path", got)
	}
}

func TestDownloadPBFsParallel_DownloadsInParallel(t *testing.T) {
	const delay = 50 * time.Millisecond

	var inflight atomic.Int32
	var maxInflight atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inflight.Add(1)
		defer inflight.Add(-1)
		for {
			old := maxInflight.Load()
			if cur <= old || maxInflight.CompareAndSwap(old, cur) {
				break
			}
		}
		time.Sleep(delay)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("fake"))
	}))
	defer srv.Close()

	urls := []string{
		srv.URL + "/a.osm.pbf",
		srv.URL + "/b.osm.pbf",
	}

	dir := t.TempDir()
	destPaths := []string{
		filepath.Join(dir, "a.osm.pbf"),
		filepath.Join(dir, "b.osm.pbf"),
	}

	err := downloadPBFsParallel(urls, destPaths, progress.NoopDownloadProgress{})

	if err != nil {
		t.Fatalf("downloadPBFsParallel returned error: %v", err)
	}
	if maxInflight.Load() < 2 {
		t.Errorf("expected at least 2 concurrent downloads, max inflight was %d", maxInflight.Load())
	}
}

func TestDownloadPBFsParallel_ReturnsError_OnFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	dir := t.TempDir()
	err := downloadPBFsParallel(
		[]string{srv.URL + "/a.osm.pbf"},
		[]string{filepath.Join(dir, "a.osm.pbf")},
		progress.NoopDownloadProgress{},
	)
	if err == nil {
		t.Fatal("expected error for non-200 response, got nil")
	}
}

func TestRunOverpassStart_NoRegions_WithStampFile_UsesStampFileRegions(t *testing.T) {
	region := "test/region"
	dataDir := setupTestDataDir(t, region)

	// Write a stamp file so the function knows which regions are cached.
	stampFile := filepath.Join(dataDir, ".regions")
	if err := os.WriteFile(stampFile, []byte(region), 0o644); err != nil {
		t.Fatalf("writing stamp file: %v", err)
	}

	// No --regions flag; function should use stamp file regions and proceed past
	// the old "required" guard. It will fail at Docker, but NOT at the guard.
	err := RunOverpassStart("", 8080, dataDir, "", 0, nil)
	if err != nil && err.Error() == "-regions is required" {
		t.Errorf("got old 'required' error; want function to proceed using stamp file regions")
	}
	// Any other error (e.g. Docker not available) is acceptable — we only care that
	// the guard is gone.
}

func TestRunOverpassStart_NoRegions_NoStampFile_ReturnsNoCachedRegionsError(t *testing.T) {
	dataDir := t.TempDir()

	err := RunOverpassStart("", 8080, dataDir, "", 0, nil)
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	want := "no regions specified and no cached regions found; use --regions to specify regions"
	if err.Error() != want {
		t.Errorf("got error %q, want %q", err.Error(), want)
	}
}

func TestOverpassDockerRunArgs_FlushSize(t *testing.T) {
	without := overpassDockerRunArgs(8080, "/abs/db", "/abs/m.bz2", 0)
	with := overpassDockerRunArgs(8080, "/abs/db", "/abs/m.bz2", 3)

	if slices.Contains(without, "OVERPASS_FLUSH_SIZE=3") || slices.ContainsFunc(without, func(a string) bool { return strings.HasPrefix(a, "OVERPASS_FLUSH_SIZE=") }) {
		t.Errorf("flush size 0: args must not set OVERPASS_FLUSH_SIZE\ngot: %v", without)
	}
	if !slices.Contains(with, "OVERPASS_FLUSH_SIZE=3") {
		t.Errorf("args missing OVERPASS_FLUSH_SIZE=3\ngot: %v", with)
	}
	if with[len(with)-1] != overpassImage {
		t.Errorf("image must remain the last arg\ngot: %v", with)
	}
}
