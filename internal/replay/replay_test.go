package replay

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRecordThenReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rec.jsonl")
	rec, err := NewRecorder(path)
	if err != nil {
		t.Fatal(err)
	}

	var gotBody string
	src := httptest.NewServer(rec.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := new(bytes.Buffer)
		b.ReadFrom(r.Body)
		if r.Method == http.MethodPost {
			gotBody = b.String()
		}
	})))
	http.Get(src.URL + "/api/score?x=1")
	http.Post(src.URL+"/api/export", "application/json", strings.NewReader(`{"a":1}`))
	http.Get(src.URL + "/api/segments/stream")
	http.Get(src.URL + "/static/app.js")
	src.Close()
	rec.Close()

	if gotBody != `{"a":1}` {
		t.Errorf("handler saw body %q, want it intact", gotBody)
	}
	entries, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].URI != "/api/score?x=1" || entries[1].Body != `{"a":1}` {
		t.Fatalf("unexpected entries: %+v", entries)
	}

	var hits atomic.Int32
	dst := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
	}))
	defer dst.Close()
	var out bytes.Buffer
	if err := Run(Options{File: path, BaseURL: dst.URL, Concurrency: 2, Out: &out}); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 2 {
		t.Errorf("replayed %d requests, want 2", hits.Load())
	}
	if !strings.Contains(out.String(), "POST /api/export") {
		t.Errorf("report missing endpoint:\n%s", out.String())
	}
}
