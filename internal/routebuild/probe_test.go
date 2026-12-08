package routebuild

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yardbirdsax/twisty/internal/geocode"
)

// healthyValhalla answers /locate with an edge right at the map center.
func healthyValhalla() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"edges":[{"distance":1}]}]`)) //nolint:errcheck
	}))
}

func probeFixture(t *testing.T, valhallaURL, overpassURL string) http.Handler {
	t.Helper()
	h, err := newHostedRuntime(validHosted(t))
	if err != nil {
		t.Fatal(err)
	}
	s := &buildServer{valhallaURL: valhallaURL, overpassURL: overpassURL, center: geocode.Result{DisplayName: "x"}}
	return h.probeHandler(s)
}

func get(h http.Handler, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	return rec
}

func TestReadyzOKWhenAllDependenciesUp(t *testing.T) {
	v := healthyValhalla()
	defer v.Close()
	o := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(400) }))
	defer o.Close()
	if rec := get(probeFixture(t, v.URL, o.URL), "/readyz"); rec.Code != http.StatusOK {
		t.Fatalf("readyz = %d, want 200: %s", rec.Code, rec.Body)
	}
}

func TestReadyzNamesEachFailingDependency(t *testing.T) {
	v := healthyValhalla()
	defer v.Close()
	o := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer o.Close()
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	downURL := down.URL
	down.Close()

	for name, tc := range map[string]struct{ valhalla, overpass, cause string }{
		"valhalla down": {downURL, o.URL, "Routing server"},
		"overpass down": {v.URL, downURL, "Overpass is unreachable"},
		"overpass 5xx":  {v.URL, httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(502) })).URL, "Overpass returned HTTP 502"},
	} {
		rec := get(probeFixture(t, tc.valhalla, tc.overpass), "/readyz")
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s: readyz = %d, want 503", name, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), tc.cause) {
			t.Errorf("%s: body %q does not name %q", name, rec.Body, tc.cause)
		}
	}
}

func TestHealthzStaysGreenDuringUpstreamOutage(t *testing.T) {
	h := probeFixture(t, "http://127.0.0.1:1", "http://127.0.0.1:1")
	if rec := get(h, "/healthz"); rec.Code != http.StatusOK {
		t.Fatalf("healthz = %d, want 200", rec.Code)
	}
}

func TestProbeListenerServesNothingElse(t *testing.T) {
	h := probeFixture(t, "http://127.0.0.1:1", "http://127.0.0.1:1")
	for _, path := range []string{"/debug/pprof/", "/debug/pprof/cmdline", "/api/debug/tiles", "/api/health", "/"} {
		if rec := get(h, path); rec.Code != http.StatusNotFound {
			t.Errorf("probe %s = %d, want 404", path, rec.Code)
		}
	}
}

func TestProbeRoutesAbsentFromPublicListener(t *testing.T) {
	g := (&buildServer{}).hostedHandler(testAuthHandler(t), nil)
	for _, path := range []string{"/healthz", "/readyz"} {
		if rec := get(g, path); rec.Code == http.StatusOK {
			t.Errorf("public %s served 200", path)
		}
	}
}

func TestProbeAddrValidation(t *testing.T) {
	for name, set := range map[string]func(*Params){
		"bad address":    func(p *Params) { p.ProbeAddr = "nope" },
		"same as listen": func(p *Params) { p.ProbeAddr = p.ListenAddr },
		"same as admin":  func(p *Params) { p.ProbeAddr = p.AdminAddr },
	} {
		p := validHosted(t)
		set(&p)
		if _, err := newHostedRuntime(p); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	p := validHosted(t)
	p.ProbeAddr = "0.0.0.0:8082"
	if _, err := newHostedRuntime(p); err != nil {
		t.Errorf("non-loopback probe address must be allowed: %v", err)
	}
	if (Params{ProbeAddr: ":8082"}).validateHosted() == nil {
		t.Error("--probe-addr without --hosted must be rejected")
	}
}
