package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yardbirdsax/twisty/internal/progress"
)

func TestGeofabrikHead_StalledServerFailsWithinTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	up := geofabrikUpstream{client: srv.Client(), baseURL: srv.URL, headTimeout: 100 * time.Millisecond}

	start := time.Now()
	_, err := up.Head(context.Background(), "north-america/us/vermont")
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected an error from a stalled server")
	}
	if elapsed > 2*time.Second {
		t.Errorf("Head took %v, want it bounded by the timeout", elapsed)
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Errorf("error %q should name the timeout", err)
	}
}

func TestGeofabrikDownload_NotSubjectToHeadTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
		time.Sleep(300 * time.Millisecond)
		w.Write([]byte("pbf-bytes"))
	}))
	defer srv.Close()

	up := geofabrikUpstream{client: srv.Client(), baseURL: srv.URL, headTimeout: 50 * time.Millisecond}
	dest := t.TempDir() + "/r.osm.pbf"
	if _, err := up.Download(context.Background(), "north-america/us/vermont", dest, progress.NoopFileDownloadProgress{}); err != nil {
		t.Fatalf("download should not be bound by head timeout: %v", err)
	}
}
