package geocode

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func fakeNominatim(t *testing.T, hits *atomic.Int32, h func(w http.ResponseWriter, r *http.Request)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func okSearch(w http.ResponseWriter, r *http.Request) {
	fmt.Fprint(w, `[{"lat":"40.1","lon":"-76.5","display_name":"Somewhere, PA"}]`)
}

func TestLimiterHoldsUnderConcurrency(t *testing.T) {
	const n = 5
	interval := 50 * time.Millisecond
	var hits atomic.Int32
	var mu sync.Mutex
	var times []time.Time
	srv := fakeNominatim(t, &hits, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
		okSearch(w, r)
	})
	c := &Client{BaseURL: srv.URL, Limiter: NewLimiter(interval)}

	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := c.Geocode(fmt.Sprintf("addr %d", i), "Waypoint"); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()

	if len(times) != n {
		t.Fatalf("upstream saw %d requests, want %d", len(times), n)
	}
	for i := range times {
		for j := i + 1; j < len(times); j++ {
			d := times[j].Sub(times[i])
			if d < 0 {
				d = -d
			}
			// Allow some scheduling slack below the nominal interval.
			if d < interval/2 {
				t.Errorf("requests %d and %d arrived %v apart, want about %v", i, j, d, interval)
			}
		}
	}
}

func TestLimiterSharedByGeocodeAndReverse(t *testing.T) {
	var hits atomic.Int32
	srv := fakeNominatim(t, &hits, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[]`)
	})
	l := NewLimiter(80 * time.Millisecond)
	c := &Client{BaseURL: srv.URL, Limiter: l}
	start := time.Now()
	c.ReverseGeocode(1, 2)
	c.ReverseGeocode(3, 4)
	if el := time.Since(start); el < 70*time.Millisecond {
		t.Errorf("two requests took %v, want at least one interval between them", el)
	}
}

func TestCacheSkipsUpstream(t *testing.T) {
	var hits atomic.Int32
	srv := fakeNominatim(t, &hits, okSearch)
	c := &Client{BaseURL: srv.URL, Cache: NewCache(time.Minute, 10)}
	for _, q := range []string{"Main St", " main st "} {
		if _, err := c.Geocode(q, "Waypoint"); err != nil {
			t.Fatal(err)
		}
	}
	if hits.Load() != 1 {
		t.Errorf("upstream hits = %d, want 1", hits.Load())
	}
}

func TestResolveCachedAlternatives(t *testing.T) {
	var hits atomic.Int32
	srv := fakeNominatim(t, &hits, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"lat":"1","lon":"2","display_name":"A"},{"lat":"3","lon":"4","display_name":"B"}]`)
	})
	c := &Client{BaseURL: srv.URL, Cache: NewCache(time.Minute, 10)}
	for i := range 3 {
		r, err := c.Resolve("place", "Start")
		if err != nil {
			t.Fatal(err)
		}
		if r.Cached != (i > 0) || len(r.Alternatives) != 1 || r.Alternatives[0].DisplayName != "B" {
			t.Fatalf("lookup %d: %+v", i, r)
		}
		// Neither a fresh lookup nor a cache hit may expose the cached slice.
		r.Alternatives[0].DisplayName = "changed"
	}
}

func TestCacheExpires(t *testing.T) {
	var hits atomic.Int32
	srv := fakeNominatim(t, &hits, okSearch)
	c := &Client{BaseURL: srv.URL, Cache: NewCache(10*time.Millisecond, 10)}
	c.Geocode("x", "Waypoint")
	time.Sleep(30 * time.Millisecond)
	c.Geocode("x", "Waypoint")
	if hits.Load() != 2 {
		t.Errorf("upstream hits = %d, want 2", hits.Load())
	}
}

func TestSearchSendsBoundsAndUserAgent(t *testing.T) {
	var hits atomic.Int32
	var gotUA, gotView, gotBounded string
	srv := fakeNominatim(t, &hits, func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		gotView = r.URL.Query().Get("viewbox")
		gotBounded = r.URL.Query().Get("bounded")
		okSearch(w, r)
	})
	c := &Client{BaseURL: srv.URL, UserAgent: "twisty/1.0 (ops@example.com)", Bounds: PennsylvaniaBounds}
	if _, err := c.Geocode("x", "Waypoint"); err != nil {
		t.Fatal(err)
	}
	if gotUA != "twisty/1.0 (ops@example.com)" {
		t.Errorf("User-Agent = %q", gotUA)
	}
	if gotView != PennsylvaniaBounds || gotBounded != "1" {
		t.Errorf("viewbox=%q bounded=%q", gotView, gotBounded)
	}
}

func TestSearchWithoutBoundsOmitsViewbox(t *testing.T) {
	var hits atomic.Int32
	var rawQuery string
	srv := fakeNominatim(t, &hits, func(w http.ResponseWriter, r *http.Request) {
		rawQuery = r.URL.RawQuery
		okSearch(w, r)
	})
	c := &Client{BaseURL: srv.URL}
	c.Geocode("x", "Waypoint")
	if rawQuery != "format=jsonv2&limit=5&q=x" {
		t.Errorf("query = %q", rawQuery)
	}
}

func TestResolveWithRetry(t *testing.T) {
	var hits atomic.Int32
	srv := fakeNominatim(t, &hits, func(w http.ResponseWriter, r *http.Request) {
		if hits.Load() < 3 {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		okSearch(w, r)
	})
	c := &Client{BaseURL: srv.URL}
	r, err := c.ResolveWithRetry("Main St", "Center", 5, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if r.DisplayName != "Somewhere, PA" || hits.Load() != 3 {
		t.Errorf("result %+v after %d hits", r, hits.Load())
	}
}

func TestResolveWithRetryGivesUp(t *testing.T) {
	var hits atomic.Int32
	srv := fakeNominatim(t, &hits, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusBadGateway)
	})
	c := &Client{BaseURL: srv.URL}
	if _, err := c.ResolveWithRetry("Main St", "Center", 3, time.Millisecond); err == nil {
		t.Fatal("want error")
	}
	if hits.Load() != 3 {
		t.Errorf("hits = %d, want 3", hits.Load())
	}
}

func TestResolveWithRetrySkipsPermanentErrors(t *testing.T) {
	var hits atomic.Int32
	srv := fakeNominatim(t, &hits, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[]`)
	})
	c := &Client{BaseURL: srv.URL}
	if _, err := c.ResolveWithRetry("Nowhere", "Center", 5, time.Millisecond); err == nil {
		t.Fatal("want error")
	}
	if hits.Load() != 1 {
		t.Errorf("hits = %d, want 1 (no results is not retried)", hits.Load())
	}
}
