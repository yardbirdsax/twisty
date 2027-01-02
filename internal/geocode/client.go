package geocode

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yardbirdsax/twisty/internal/metrics"
)

// DefaultBaseURL is the public Nominatim instance, used when no base URL is configured.
const DefaultBaseURL = "https://nominatim.openstreetmap.org"

// PennsylvaniaBounds is the Pennsylvania bounding box as "minLon,minLat,maxLon,maxLat".
const PennsylvaniaBounds = "-80.52,39.72,-74.69,42.27"

var (
	// ErrNoResults means Nominatim answered but found nothing. Retrying will not help.
	ErrNoResults = errors.New("no results found")
	// ErrUpstream means Nominatim could not be reached or answered with an error status.
	// It may be transient, so callers can retry.
	ErrUpstream = errors.New("nominatim unavailable")
)

var httpClient = &http.Client{Timeout: 10 * time.Second, Transport: metrics.Transport("nominatim")}

// Client talks to one Nominatim instance. The zero value (plus a BaseURL)
// sends every request immediately, with no cache and no bounds.
type Client struct {
	BaseURL   string   // empty means DefaultBaseURL
	UserAgent string   // empty means "twisty/1.0"
	Bounds    string   // "minLon,minLat,maxLon,maxLat"; when set, searches are restricted to it
	Limiter   *Limiter // when set, every upstream request waits for it
	Cache     *Cache   // when set, successful lookups are remembered
}

// Default is the client behind the package-level functions: public Nominatim,
// no limiter, no cache.
var Default = &Client{}

func (c *Client) baseURL() string {
	if c.BaseURL == "" {
		return DefaultBaseURL
	}
	return strings.TrimRight(c.BaseURL, "/")
}

func (c *Client) userAgent() string {
	if c.UserAgent == "" {
		return "twisty/1.0"
	}
	return c.UserAgent
}

// get waits for the limiter, then fetches reqURL and returns the body of a 200 response.
func (c *Client) get(reqURL string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, fmt.Errorf("creating request: %w", err)
	}
	req.Header.Set("User-Agent", c.userAgent())

	if c.Limiter != nil {
		c.Limiter.Wait()
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUpstream, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: returned %s", ErrUpstream, resp.Status)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("%w: reading response: %w", ErrUpstream, err)
	}
	return body, nil
}

// Geocode queries Nominatim for address and returns the best match and its alternatives.
func (c *Client) Geocode(address, label string) (Result, error) {
	key := "s:" + strings.ToLower(strings.TrimSpace(address))
	if r, ok := c.Cache.get(key); ok {
		r.Cached = true
		return r, nil
	}

	q := url.Values{"q": {address}, "format": {"jsonv2"}, "limit": {"5"}}
	if c.Bounds != "" {
		q.Set("viewbox", c.Bounds)
		q.Set("bounded", "1")
	}
	body, err := c.get(c.baseURL() + "/search?" + q.Encode())
	if err != nil {
		return Result{}, fmt.Errorf("geocoding %s %q: %w", label, address, err)
	}
	var results []nominatimResult
	if err := json.Unmarshal(body, &results); err != nil {
		return Result{}, fmt.Errorf("parsing response: %w", err)
	}
	r, err := processNominatimResults(results, address, label)
	if err != nil {
		return Result{}, err
	}
	c.Cache.put(key, r)
	return r, nil
}

// reverseNominatimResult is the JSON shape returned by the Nominatim reverse API.
type reverseNominatimResult struct {
	DisplayName string `json:"display_name"`
}

// ReverseGeocode queries Nominatim for the address at the given coordinates.
// Returns a Result with DisplayName set; returns an empty DisplayName (not an error)
// if Nominatim returns no result.
func (c *Client) ReverseGeocode(lat, lon float64) (Result, error) {
	latStr := strconv.FormatFloat(lat, 'f', -1, 64)
	lonStr := strconv.FormatFloat(lon, 'f', -1, 64)
	key := "r:" + strconv.FormatFloat(lat, 'f', 5, 64) + "," + strconv.FormatFloat(lon, 'f', 5, 64)
	if r, ok := c.Cache.get(key); ok {
		return Result{Lat: lat, Lon: lon, DisplayName: r.DisplayName}, nil
	}

	q := url.Values{"lat": {latStr}, "lon": {lonStr}, "format": {"jsonv2"}}
	body, err := c.get(c.baseURL() + "/reverse?" + q.Encode())
	if err != nil {
		return Result{}, fmt.Errorf("reverse geocoding (%.4f, %.4f): %w", lat, lon, err)
	}
	var raw reverseNominatimResult
	if err := json.Unmarshal(body, &raw); err != nil {
		return Result{}, fmt.Errorf("parsing reverse geocode response: %w", err)
	}
	r := Result{Lat: lat, Lon: lon, DisplayName: raw.DisplayName}
	c.Cache.put(key, r)
	return r, nil
}

// Resolve classifies the input and either returns parsed coords directly
// or calls Geocode. label is "Origin" or "Destination".
func (c *Client) Resolve(input, label string) (Result, error) {
	isCoord, lat, lon, err := Classify(input)
	if err != nil {
		return Result{}, err
	}
	if isCoord {
		return Result{Lat: lat, Lon: lon, Direct: true}, nil
	}
	return c.Geocode(input, label)
}

// ResolveWithRetry is Resolve, but retries up to attempts times, sleeping
// delay (doubling each time) between tries, while the failure is ErrUpstream.
// Any other error is returned at once.
func (c *Client) ResolveWithRetry(input, label string, attempts int, delay time.Duration) (Result, error) {
	for i := 1; ; i++ {
		r, err := c.Resolve(input, label)
		if err == nil || !errors.Is(err, ErrUpstream) || i >= attempts {
			return r, err
		}
		time.Sleep(delay)
		delay *= 2
	}
}

// Limiter spaces out requests so a shared egress IP stays inside Nominatim's
// usage policy. It is the single place the limit lives: share one *Limiter
// between every Client that talks to the same Nominatim, and wrap or replace
// it there for per-user limits.
type Limiter struct {
	interval time.Duration
	mu       sync.Mutex
	next     time.Time
}

// NewLimiter returns a Limiter that lets one request through per interval.
func NewLimiter(interval time.Duration) *Limiter {
	return &Limiter{interval: interval}
}

// Wait blocks until the caller's turn. Concurrent callers each get their own
// slot, one interval apart, in arrival order.
func (l *Limiter) Wait() {
	l.mu.Lock()
	slot := time.Now()
	if l.next.After(slot) {
		slot = l.next
	}
	l.next = slot.Add(l.interval)
	l.mu.Unlock()
	time.Sleep(time.Until(slot))
}

// Cache remembers successful lookups for a short time. A nil *Cache is valid and remembers nothing.
type Cache struct {
	ttl     time.Duration
	max     int
	mu      sync.Mutex
	entries map[string]cacheEntry
}

type cacheEntry struct {
	result  Result
	expires time.Time
}

// NewCache returns a Cache holding at most max entries, each for ttl.
func NewCache(ttl time.Duration, max int) *Cache {
	return &Cache{ttl: ttl, max: max, entries: map[string]cacheEntry{}}
}

func (c *Cache) get(key string) (Result, bool) {
	if c == nil {
		return Result{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || time.Now().After(e.expires) {
		delete(c.entries, key)
		return Result{}, false
	}
	e.result.Alternatives = slices.Clone(e.result.Alternatives)
	return e.result, true
}

func (c *Cache) put(key string, r Result) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= c.max {
		now := time.Now()
		for k, e := range c.entries {
			if now.After(e.expires) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= c.max {
			clear(c.entries) // simple and bounded; the cache is only a short-lived courtesy
		}
	}
	r.Alternatives = slices.Clone(r.Alternatives)
	c.entries[key] = cacheEntry{result: r, expires: time.Now().Add(c.ttl)}
}
