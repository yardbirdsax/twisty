package routebuild

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yardbirdsax/twisty/internal/geocode"
)

func TestTileImgSrc(t *testing.T) {
	got, err := tileImgSrc(DefaultTileURL)
	if err != nil || got != "https://*.tile.openstreetmap.org" {
		t.Errorf("default: got %q, %v", got, err)
	}
	got, err = tileImgSrc("https://tiles.example.com/{z}/{x}/{y}.png")
	if err != nil || got != "https://tiles.example.com" {
		t.Errorf("custom: got %q, %v", got, err)
	}
	for _, bad := range []string{"ftp://x/{z}/{x}/{y}", "https://x/{z}/{x}", "/{z}/{x}/{y}"} {
		if _, err := tileImgSrc(bad); err == nil {
			t.Errorf("tileImgSrc(%q) = nil error, want error", bad)
		}
	}
}

func TestHandleIndexInjectsTileConfig(t *testing.T) {
	srv := &buildServer{tileURL: "https://tiles.example.com/{z}/{x}/{y}.png", tileAttrib: `Tiles by <b>Example</b>`}
	w := httptest.NewRecorder()
	srv.handleIndex(w, httptest.NewRequest("GET", "/", nil))
	body := w.Body.String()
	if !strings.Contains(body, `tileUrl:"https://tiles.example.com/{z}/{x}/{y}.png"`) {
		t.Error("custom tile URL not injected")
	}
	if !strings.Contains(body, `tileAttribution:"Tiles by \u003cb\u003eExample\u003c/b\u003e"`) {
		t.Error("attribution not injected as an escaped JS string")
	}
}

func TestHandleIndexDefaultsTileConfig(t *testing.T) {
	w := httptest.NewRecorder()
	(&buildServer{}).handleIndex(w, httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(w.Body.String(), `tileUrl:"`+DefaultTileURL+`"`) {
		t.Error("default tile URL missing")
	}
}

func TestNewGeocoder(t *testing.T) {
	c := newGeocoder(Params{NominatimURL: "http://n", NominatimContact: "ops@example.com"}, false)
	if c.BaseURL != "http://n" || c.UserAgent != "twisty/1.0 (ops@example.com)" || c.Bounds != "" || c.Limiter == nil || c.Cache == nil {
		t.Errorf("local geocoder: %+v", c)
	}
	if c := newGeocoder(Params{}, true); c.Bounds != geocode.PennsylvaniaBounds {
		t.Errorf("hosted default bounds = %q", c.Bounds)
	}
	if c := newGeocoder(Params{GeocodeBounds: "1,2,3,4"}, true); c.Bounds != "1,2,3,4" {
		t.Errorf("explicit bounds = %q", c.Bounds)
	}
}

// Geocode and reverse-geocode handlers share one limiter, so concurrent
// requests of both kinds reach the upstream one interval apart.
func TestHandlersShareNominatimThrottle(t *testing.T) {
	var mu sync.Mutex
	var times []time.Time
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/reverse") {
			fmt.Fprint(w, `{"display_name":"x"}`)
			return
		}
		fmt.Fprint(w, `[{"lat":"40","lon":"-76","display_name":"y"}]`)
	}))
	defer up.Close()
	interval := 60 * time.Millisecond
	srv := &buildServer{geocoder: &geocode.Client{BaseURL: up.URL, Limiter: geocode.NewLimiter(interval)}}

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			w := httptest.NewRecorder()
			if i%2 == 0 {
				srv.handleGeocode(w, httptest.NewRequest("GET", fmt.Sprintf("/api/geocode?q=a%d", i), nil))
			} else {
				srv.handleReverseGeocode(w, httptest.NewRequest("GET", fmt.Sprintf("/api/reverse-geocode?lat=%d&lon=1", i), nil))
			}
		}(i)
	}
	wg.Wait()

	for i := range times {
		for j := i + 1; j < len(times); j++ {
			d := times[j].Sub(times[i])
			if d < 0 {
				d = -d
			}
			if d < interval/2 {
				t.Errorf("upstream requests %d and %d only %v apart", i, j, d)
			}
		}
	}
}
