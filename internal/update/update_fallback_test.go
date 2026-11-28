package update

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yardbirdsax/twisty/internal/progress"
)

const fallbackRegion = "north-america/us/vermont"

// geofabrikFake mimics Geofabrik: -latest redirects to a dated file named for
// "today" (2026-11-28), which answers todayStatus; yesterday's file answers 200
// with yesterdayModified.
type geofabrikFake struct {
	*httptest.Server
	todayStatus       int
	yesterdayStatus   int
	yesterdayModified time.Time
	yesterdayGets     atomic.Int32
}

func newGeofabrikFake(t *testing.T, todayStatus int) *geofabrikFake {
	t.Helper()
	f := &geofabrikFake{
		todayStatus:       todayStatus,
		yesterdayStatus:   http.StatusOK,
		yesterdayModified: time.Date(2026, 11, 27, 21, 0, 0, 0, time.UTC),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/north-america/us/vermont/vermont-latest.osm.pbf", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/dl/vermont-261128.osm.pbf", http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("/dl/vermont-261128.osm.pbf", func(w http.ResponseWriter, r *http.Request) {
		if f.todayStatus == http.StatusOK {
			w.Header().Set("Last-Modified", time.Date(2026, 11, 28, 1, 0, 0, 0, time.UTC).Format(http.TimeFormat))
			w.Write([]byte("today-pbf"))
			return
		}
		w.WriteHeader(f.todayStatus)
	})
	mux.HandleFunc("/dl/vermont-261127.osm.pbf", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			f.yesterdayGets.Add(1)
		}
		if f.yesterdayStatus != http.StatusOK {
			w.WriteHeader(f.yesterdayStatus)
			return
		}
		w.Header().Set("Last-Modified", f.yesterdayModified.Format(http.TimeFormat))
		w.Write([]byte("yesterday-pbf"))
	})
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

func (f *geofabrikFake) upstream() geofabrikUpstream {
	return geofabrikUpstream{client: f.Client(), baseURL: f.URL}
}

func TestGeofabrikHead_FallsBackToPreviousDayWhenTodaysFileIsNotPublished(t *testing.T) {
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusNotFound} {
		f := newGeofabrikFake(t, status)

		info, err := f.upstream().Head(context.Background(), fallbackRegion)
		if err != nil {
			t.Fatalf("status %d: Head should fall back to yesterday's file: %v", status, err)
		}
		if !info.LastModified.Equal(f.yesterdayModified) {
			t.Errorf("status %d: LastModified = %v, want yesterday's %v", status, info.LastModified, f.yesterdayModified)
		}
		if info.FallbackDate != "2026-11-27" {
			t.Errorf("status %d: FallbackDate = %q, want 2026-11-27", status, info.FallbackDate)
		}
	}
}

func TestGeofabrikHead_BothDatedFilesFailingReturnsTheOriginalError(t *testing.T) {
	f := newGeofabrikFake(t, http.StatusServiceUnavailable)
	f.yesterdayStatus = http.StatusNotFound

	_, err := f.upstream().Head(context.Background(), fallbackRegion)
	if err == nil {
		t.Fatal("expected an error when both dated files fail")
	}
	if !strings.Contains(err.Error(), "503") || !strings.Contains(err.Error(), "vermont-261128") {
		t.Errorf("error %q should be today's original 503 for the 261128 file", err)
	}
}

func TestGeofabrikHead_HealthyUpstreamReportsNoFallback(t *testing.T) {
	f := newGeofabrikFake(t, http.StatusOK)

	info, err := f.upstream().Head(context.Background(), fallbackRegion)
	if err != nil {
		t.Fatal(err)
	}
	if info.FallbackDate != "" {
		t.Errorf("FallbackDate = %q, want empty when today's file is served", info.FallbackDate)
	}
}

func TestGeofabrikDownload_FallsBackToPreviousDay(t *testing.T) {
	f := newGeofabrikFake(t, http.StatusServiceUnavailable)
	dest := filepath.Join(t.TempDir(), "vermont.osm.pbf")

	info, err := f.upstream().Download(context.Background(), fallbackRegion, dest, progress.NoopFileDownloadProgress{})
	if err != nil {
		t.Fatalf("Download should fall back to yesterday's file: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != "yesterday-pbf" {
		t.Fatalf("dest = %q, %v; want yesterday's bytes", got, err)
	}
	if info.FallbackDate != "2026-11-27" || !info.LastModified.Equal(f.yesterdayModified) {
		t.Errorf("info = %+v, want fallback 2026-11-27 with yesterday's Last-Modified", info)
	}
}

func TestDownloadPBF_FallsBackToPreviousDayAndWarns(t *testing.T) {
	f := newGeofabrikFake(t, http.StatusNotFound)
	dest := filepath.Join(t.TempDir(), "vermont.osm.pbf")

	var buf bytes.Buffer
	prev := logWriterForTest(&buf)
	defer prev()

	if err := downloadPBF(geofabrikPBFURL(f.URL, fallbackRegion), dest, progress.NoopFileDownloadProgress{}); err != nil {
		t.Fatalf("downloadPBF should fall back: %v", err)
	}
	if got, _ := os.ReadFile(dest); string(got) != "yesterday-pbf" {
		t.Errorf("dest = %q, want yesterday's bytes", got)
	}
	if !strings.Contains(buf.String(), "2026-11-27") {
		t.Errorf("warning %q should name the date used", buf.String())
	}
}

func TestUpdate_FallbackFileNotNewerThanHeldDataIsUpToDateAndNotDownloaded(t *testing.T) {
	f := newGeofabrikFake(t, http.StatusServiceUnavailable)
	e := newUpdaterEnv(t)
	e.load("valhalla", fallbackRegion, f.yesterdayModified, f.yesterdayModified)
	deps := e.deps()
	deps.Upstream = f.upstream()

	rep, err := Update(context.Background(), deps, UpdateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rs := findRegion(t, findService(t, rep, "valhalla"), fallbackRegion)
	if rs.Changed || rs.Reason != "up to date" {
		t.Errorf("verdict = %+v, want up to date", rs)
	}
	if n := f.yesterdayGets.Load(); n != 0 {
		t.Errorf("fallback file was downloaded %d time(s), want none", n)
	}
	var out bytes.Buffer
	renderUpdateReport(&out, rep, UpdateOptions{})
	if !strings.Contains(out.String(), "2026-11-27") {
		t.Errorf("report should warn which date was used, without --verbose:\n%s", out.String())
	}
}

// logWriterForTest sends the standard logger to w and returns a restore func.
func logWriterForTest(w *bytes.Buffer) func() {
	prevW, prevF := log.Writer(), log.Flags()
	log.SetOutput(w)
	log.SetFlags(0)
	return func() { log.SetOutput(prevW); log.SetFlags(prevF) }
}
