// Package replay records the /api/* requests a browser session makes to the
// build server and replays them later, so before/after performance runs use
// the same workload.
package replay

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const maxBodyBytes = 10 << 20

// streamPath is a long-lived SSE connection. It never finishes, so it is
// neither recorded nor replayed.
const streamPath = "/api/segments/stream"

// Entry is one recorded request: one JSON object per line in the file.
type Entry struct {
	OffsetMS int64  `json:"offset_ms"` // time since recording started
	Method   string `json:"method"`
	URI      string `json:"uri"` // path plus query
	Body     string `json:"body,omitempty"`
}

// Recorder appends API requests to a JSONL file.
type Recorder struct {
	mu    sync.Mutex
	file  *os.File
	enc   *json.Encoder
	start time.Time
}

// NewRecorder creates (truncating) the file at path.
func NewRecorder(path string) (*Recorder, error) {
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	return &Recorder{file: f, enc: json.NewEncoder(f), start: time.Now()}, nil
}

// Close closes the underlying file.
func (r *Recorder) Close() error {
	return r.file.Close()
}

// Middleware records each /api/* request, then passes it on unchanged.
func (r *Recorder) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasPrefix(req.URL.Path, "/api/") && req.URL.Path != streamPath {
			r.record(req)
		}
		next.ServeHTTP(w, req)
	})
}

func (r *Recorder) record(req *http.Request) {
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(io.LimitReader(req.Body, maxBodyBytes))
		req.Body = io.NopCloser(bytes.NewReader(body))
	}
	e := Entry{
		OffsetMS: time.Since(r.start).Milliseconds(),
		Method:   req.Method,
		URI:      req.URL.RequestURI(),
		Body:     string(body),
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enc.Encode(e)
}
