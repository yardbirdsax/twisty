// Package metrics holds Twisty's Prometheus registry and the HTTP
// instrumentation that feeds it. Label values are always drawn from a small,
// fixed set (registered mux patterns, method, status code, upstream name), never
// from request data such as paths, query strings, emails or coordinates.
package metrics

import (
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var registry = prometheus.NewRegistry()

var (
	httpDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "twisty_http_request_duration_seconds",
		Help:    "Inbound HTTP request duration by registered route pattern.",
		Buckets: prometheus.DefBuckets,
	}, []string{"route", "method", "code"})

	httpInFlight = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "twisty_http_requests_in_flight",
		Help: "Inbound HTTP requests currently being served.",
	})

	upstreamDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "twisty_upstream_request_duration_seconds",
		Help:    "Outbound HTTP request duration by upstream. code is \"error\" when no response was received.",
		Buckets: prometheus.DefBuckets,
	}, []string{"upstream", "code"})

	upstreamErrors = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "twisty_upstream_request_errors_total",
		Help: "Outbound HTTP requests that failed before a response was received.",
	}, []string{"upstream"})
)

func init() {
	registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		httpDuration, httpInFlight, upstreamDuration, upstreamErrors,
	)
}

// Handler serves the registry in the Prometheus text format.
func Handler() http.Handler {
	return promhttp.HandlerFor(registry, promhttp.HandlerOpts{})
}

// statusWriter records the status code written by the wrapped handler.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

// Flush keeps streaming routes (SSE) working through the wrapper.
func (w *statusWriter) Flush() {
	http.NewResponseController(w.ResponseWriter).Flush() //nolint:errcheck
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// InstrumentHTTP records duration and in-flight count for every request to
// next. The route label is the pattern mux registered for the request, so
// paths with user data cannot create new label values; unmatched requests
// share the label "unmatched".
func InstrumentHTTP(mux *http.ServeMux, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, route := mux.Handler(r)
		if route == "" {
			route = "unmatched"
		}
		httpInFlight.Inc()
		defer httpInFlight.Dec()

		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		if sw.status == 0 {
			sw.status = http.StatusOK
		}
		httpDuration.WithLabelValues(route, methodLabel(r.Method), strconv.Itoa(sw.status)).Observe(time.Since(start).Seconds())
	})
}

// methodLabel maps a request method onto the standard set so a client cannot
// create series by sending arbitrary method tokens.
func methodLabel(m string) string {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodOptions, http.MethodConnect, http.MethodTrace:
		return m
	}
	return "OTHER"
}

type roundTripper struct {
	upstream string
	base     http.RoundTripper
}

func (t roundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	start := time.Now()
	resp, err := t.base.RoundTrip(r)
	code := "error"
	if err != nil {
		upstreamErrors.WithLabelValues(t.upstream).Inc()
	} else {
		code = strconv.Itoa(resp.StatusCode)
	}
	upstreamDuration.WithLabelValues(t.upstream, code).Observe(time.Since(start).Seconds())
	return resp, err
}

// Transport wraps http.DefaultTransport to record the duration of requests to
// the named upstream.
func Transport(upstream string) http.RoundTripper {
	return roundTripper{upstream: upstream, base: http.DefaultTransport}
}
