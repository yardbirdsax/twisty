package diag

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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

func TestInflightEntries_describeWhatEachRequestIsDoing(t *testing.T) {
	captureLogs(t)
	started := make(chan uint64)
	release := make(chan struct{})
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		NoteInflight(r.Context(), "points=812 points_hash=deadbeef")
		started <- requestIDFrom(r.Context())
		<-release
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		req := httptest.NewRequest(http.MethodPost, "/api/score", nil)
		req.RemoteAddr = "127.0.0.1:51126"
		LoggingMiddleware(inner).ServeHTTP(httptest.NewRecorder(), req)
	}()
	id := <-started

	entries := inflightEntries()
	close(release)
	<-done

	if len(entries) != 1 {
		t.Fatalf("expected 1 in-flight entry, got %+v", entries)
	}
	e := entries[0]
	if e.ID != id || e.Path != "/api/score" || e.Remote != "127.0.0.1:51126" {
		t.Errorf("entry does not describe the request: %+v (want id=%d)", e, id)
	}
	if !strings.Contains(e.Note, "points_hash=deadbeef") {
		t.Errorf("expected the handler's note on the entry, got %q", e.Note)
	}
	if e.Start.IsZero() {
		t.Error("expected a start time so age can be computed")
	}
}

func TestCPUUnexplainedByRequests(t *testing.T) {
	score := inflightEntry{ID: 1, Path: "/api/score"}
	sse := inflightEntry{ID: 2, Path: "/api/segments/stream"}
	tests := []struct {
		name    string
		pct     float64
		entries []inflightEntry
		want    bool
	}{
		{"hot with nothing in flight", 300, nil, true},
		{"hot with a score request running", 300, []inflightEntry{score}, false},
		{"hot with only the long-lived SSE stream open", 300, []inflightEntry{sse}, true},
		{"hot with SSE and a score request", 300, []inflightEntry{sse, score}, false},
		{"quiet with nothing in flight", 5, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cpuUnexplainedByRequests(tt.pct, tt.entries); got != tt.want {
				t.Errorf("cpuUnexplainedByRequests(%v, %v) = %v, want %v", tt.pct, tt.entries, got, tt.want)
			}
		})
	}
}

func TestLoggingMiddleware_logsCompletionWithStatusAndDuration(t *testing.T) {
	logs := captureLogs(t)
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte("nope"))
	})

	LoggingMiddleware(inner).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/thing", nil))

	out := logs.String()
	for _, want := range []string{`msg="http done"`, "path=/api/thing", "status=404", "bytes=4", "duration_ms=", "client_gone=false"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected log to contain %q, got:\n%s", want, out)
		}
	}
}

func TestLoggingMiddleware_reportsClientGoneWhenContextCanceled(t *testing.T) {
	logs := captureLogs(t)
	ctx, cancel := context.WithCancel(context.Background())
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel() // the browser went away while the handler was still working
	})
	req := httptest.NewRequest(http.MethodPost, "/api/score", nil).WithContext(ctx)

	LoggingMiddleware(inner).ServeHTTP(httptest.NewRecorder(), req)

	if !strings.Contains(logs.String(), "client_gone=true") {
		t.Errorf("expected client_gone=true, got:\n%s", logs.String())
	}
}

func TestLoggingMiddleware_preservesFlusher(t *testing.T) {
	var flushable bool
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, flushable = w.(http.Flusher)
	})

	LoggingMiddleware(inner).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/segments/stream", nil))

	if !flushable {
		t.Error("wrapped ResponseWriter must keep http.Flusher so SSE endpoints still stream")
	}
}

func TestLoggingMiddleware_tracksInflightRequests(t *testing.T) {
	captureLogs(t)
	started := make(chan struct{})
	release := make(chan struct{})
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		LoggingMiddleware(inner).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/score", nil))
	}()
	<-started

	during := inflightSnapshot()["/api/score"]
	close(release)
	<-done
	after := inflightSnapshot()["/api/score"]

	if during != 1 {
		t.Errorf("expected 1 in-flight /api/score during the request, got %d", during)
	}
	if after != 0 {
		t.Errorf("expected 0 in-flight /api/score after the request, got %d", after)
	}
}
