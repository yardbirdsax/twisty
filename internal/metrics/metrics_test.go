package metrics

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func scrape(t *testing.T) string {
	t.Helper()
	rec := httptest.NewRecorder()
	Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body, _ := io.ReadAll(rec.Body)
	return string(body)
}

func TestInstrumentHTTPRouteLabelIsPatternNotPath(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/thing", func(w http.ResponseWriter, r *http.Request) {})
	mux.HandleFunc("/auth/callback", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusFound) })
	h := InstrumentHTTP(mux, mux)

	for _, target := range []string{
		"/api/thing?lat=40.1&lon=-75.2",
		"/auth/callback?code=secret&state=abc&email=a@example.com",
		"/no/such/path/someone@example.com",
	} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, target, nil))
	}

	out := scrape(t)
	for _, want := range []string{
		`code="200",method="GET",route="/api/thing"`,
		`code="302",method="GET",route="/auth/callback"`,
		`code="404",method="GET",route="unmatched"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing series %s", want)
		}
	}
	for _, leak := range []string{"secret", "example.com", "40.1", "-75.2", "someone"} {
		if strings.Contains(out, leak) {
			t.Errorf("metrics output leaks %q", leak)
		}
	}
}

func TestInstrumentHTTPUnknownMethodsShareOneSeries(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/m", func(w http.ResponseWriter, r *http.Request) {})
	h := InstrumentHTTP(mux, mux)
	for _, m := range []string{"FOO1", "FOO2", "FOO3"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(m, "/m", nil))
	}
	out := scrape(t)
	if !strings.Contains(out, `method="OTHER",route="/m"} 3`) {
		t.Errorf("want one OTHER series with count 3:\n%s", out)
	}
	if strings.Contains(out, "FOO") {
		t.Error("raw method leaked into labels")
	}
}

func TestTransportRecordsUpstreamAndErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	c := &http.Client{Transport: Transport("testup")}
	resp, err := c.Get(srv.URL + "/secret/path?q=1")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	srv.Close()
	if _, err := c.Get(srv.URL); err == nil {
		t.Fatal("expected error from closed server")
	}

	out := scrape(t)
	for _, want := range []string{
		`twisty_upstream_request_duration_seconds_count{code="418",upstream="testup"} 1`,
		`twisty_upstream_request_duration_seconds_count{code="error",upstream="testup"} 1`,
		`twisty_upstream_request_errors_total{upstream="testup"} 1`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s", want)
		}
	}
	if strings.Contains(out, "secret") {
		t.Error("metrics output leaks request path")
	}
}

func TestRuntimeCollectorsRegistered(t *testing.T) {
	out := scrape(t)
	for _, want := range []string{"go_goroutines", "process_open_fds", "twisty_http_requests_in_flight"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s", want)
		}
	}
}
