// route_build.go
// Package routebuild serves the interactive route-build web UI.
package routebuild

import (
	"context"
	"embed"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/yardbirdsax/twisty/internal/diag"
	"github.com/yardbirdsax/twisty/internal/geo"
	"github.com/yardbirdsax/twisty/internal/geocode"
	"github.com/yardbirdsax/twisty/internal/geojson"
	"github.com/yardbirdsax/twisty/internal/quality"
	"github.com/yardbirdsax/twisty/internal/replay"
	"github.com/yardbirdsax/twisty/internal/route"
)

//go:embed static/statusManager.js
var statusManagerJS string

//go:embed static/bindings.js
var bindingsJS string

// staticFS holds the files served under /static/: the vendored Leaflet and the
// editor scripts, so the hosted page loads no script from another origin.
//
//go:embed static/vendor static/statusManager.js static/build.js static/bindings.js
var staticFS embed.FS

//go:embed static/build.html
var buildHTML string

//go:embed static/build.js
var buildJS string

// Defaults for the map tiles the editor page loads, shared with the diag page.
const (
	DefaultTileURL         = diag.DefaultTileURL
	DefaultTileAttribution = diag.DefaultTileAttribution
)

// The public Nominatim policy allows about one request per second per client.
const (
	nominatimInterval = time.Second
	geocodeCacheTTL   = 10 * time.Minute
	geocodeCacheSize  = 1000
	startupAttempts   = 5
	startupRetryDelay = time.Second
)

// Params configures Run.
type Params struct {
	Address     string
	Port        int
	OverpassURL string
	CacheDir    string
	TileSize    float64
	FetchDelay  string
	Verbose     bool
	ValhallaURL string // base URL for the Valhalla routing API
	PprofAddr   string // loopback address for the pprof server; "off" disables it
	DiagDir     string // where automatic high-CPU captures are written
	RecordPath  string // if set (local mode only), append every /api/* request to this JSONL file

	OnCenterResolved func(geocode.Result) // optional startup confirmation, never called for HTTP requests

	NominatimURL     string // Nominatim base URL for geocoding
	NominatimContact string // contact address added to the Nominatim User-Agent
	GeocodeBounds    string // "minLon,minLat,maxLon,maxLat"; empty means unbounded (Pennsylvania when hosted)
	TileURL          string // Leaflet tile URL template
	TileAttribution  string // attribution shown on the map

	// Hosted turns on invite-only OIDC sign-in (see hosted.go). The fields
	// below are used only when Hosted is set, and are rejected otherwise.
	Hosted           bool
	PublicURL        string // externally visible https origin; the OIDC redirect URI derives from it
	OIDCIssuer       string // empty means Google
	OIDCClientID     string
	OIDCClientSecret string
	CookieKey        string        // base64 of 32 random bytes
	AccountKey       string        // base64 of 32 random bytes
	InvitesPath      string        // invite allowlist file
	SessionLifetime  time.Duration // zero means hostedauth.DefaultSessionLifetime
	ListenAddr       string        // public listener
	AdminAddr        string        // private listener: health, pprof, debug
	AllowPublicAdmin bool          // permit a non-loopback admin address
	ProbeAddr        string        // optional health-only listener for kubelet probes; empty disables it
	Debug            bool          // hosted mode ignores Verbose unless this is set
	TrustedProxies   []string      // CIDRs allowed to set ClientIPHeader
	ClientIPHeader   string        // header carrying the client address chain; both empty ignores it
	RoutesBucket     string        // S3 bucket for shared route bodies; set together with RoutesTable
	RoutesTable      string        // DynamoDB table for shared route links; set together with RoutesBucket
}

// Run starts the route-build web server and blocks until it exits.
func Run(p Params) error {
	if p.Address == "" {
		return fmt.Errorf("--address is required")
	}
	if p.TileURL == "" {
		p.TileURL = DefaultTileURL
	}
	if p.TileAttribution == "" {
		p.TileAttribution = DefaultTileAttribution
	}
	if _, err := tileImgSrc(p.TileURL); err != nil {
		return err
	}
	// Hosted mode fails closed before any network or listener work.
	var hosted *hostedRuntime
	if p.Hosted || p.hostedFlagsSet() {
		var err error
		if hosted, err = newHostedRuntime(p); err != nil {
			return err
		}
	}

	// Hosted mode ignores -v: debug logs can carry request detail.
	if p.Verbose && (hosted == nil || p.Debug) {
		slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
			Level: slog.LevelDebug,
		})))
	}

	// Hosted mode serves pprof on the private admin listener instead.
	if hosted == nil {
		_, stopPprof, err := diag.StartPprof(p.PprofAddr, os.Stderr)
		if err != nil {
			return err
		}
		defer stopPprof()
	}
	diagDir := p.DiagDir
	if diagDir == "" {
		home, _ := os.UserHomeDir()
		diagDir = filepath.Join(home, ".twisty", "diag")
	}
	statsCtx, stopStats := context.WithCancel(context.Background())
	defer stopStats()
	diag.StartStatsLogger(statsCtx, diag.StatsInterval, diagDir, diag.DefaultHotTracker())

	geocoder := newGeocoder(p, hosted != nil)

	center, err := geocoder.ResolveWithRetry(p.Address, "Center", startupAttempts, startupRetryDelay)
	if err != nil {
		return fmt.Errorf("geocoding address: %w", err)
	}
	if p.OnCenterResolved != nil {
		p.OnCenterResolved(center)
	}

	cacheDir := p.CacheDir
	if cacheDir == "" {
		home, _ := os.UserHomeDir()
		cacheDir = home + "/.twisty/cache/overpass/"
	}

	broker := newSSEBroker()
	go broker.run()

	srv := &buildServer{
		center:      center,
		geocoder:    geocoder,
		tileURL:     p.TileURL,
		tileAttrib:  p.TileAttribution,
		overpassURL: p.OverpassURL,
		valhallaURL: p.ValhallaURL,
		cacheDir:    cacheDir,
		tileSize:    p.TileSize,
		fetchDelay:  p.FetchDelay,
		tileReady:   make(chan quality.Tile, 64),
		broker:      broker,
	}
	srv.tileSet() // build eagerly so it's ready before the broadcaster starts
	go srv.runTileSSEBroadcaster()

	if hosted != nil {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
		defer stop()
		return hosted.serve(ctx, srv, center)
	}

	mux := srv.newMux()

	addr := fmt.Sprintf("127.0.0.1:%d", p.Port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("cannot listen on port %d: %w", p.Port, err)
	}

	fmt.Fprintf(os.Stderr, "Map centered on %s (%.5f, %.5f)\n", center.DisplayName, center.Lat, center.Lon)
	fmt.Fprintf(os.Stderr, "Listening on http://127.0.0.1:%d\n", p.Port)
	if h := probeRouting(p.ValhallaURL, center); !h.OK {
		fmt.Fprintf(os.Stderr, "warning: %s\n", h.Message)
	}
	var handler http.Handler = mux
	if p.RecordPath != "" {
		rec, err := replay.NewRecorder(p.RecordPath)
		if err != nil {
			return fmt.Errorf("opening --record-requests file: %w", err)
		}
		defer rec.Close()
		handler = rec.Middleware(handler)
		fmt.Fprintf(os.Stderr, "Recording API requests to %s\n", p.RecordPath)
	}
	return http.Serve(ln, diag.LoggingMiddleware(handler))
}

// newMux registers every route the build server serves. Each pattern added
// here needs a rule in hostedPolicy; TestHostedPolicyCoversEveryRoute fails
// otherwise.
func (s *buildServer) newMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/route-leg", s.handleRouteLeg)
	mux.HandleFunc("/api/health", s.handleHealth)
	mux.HandleFunc("/api/score", s.handleScore)
	mux.HandleFunc("/api/score/viewport", s.handleViewportScore)
	mux.HandleFunc("/api/export", s.handleExport)
	mux.HandleFunc("/api/segments", s.handleSegments)
	mux.HandleFunc("/api/segments/stream", s.handleSegmentsStream)
	mux.HandleFunc("/api/road-segments", s.handleRoadSegments)
	mux.HandleFunc("/api/tiles", s.handleTiles)
	mux.HandleFunc("/api/debug/tiles", s.handleDebugTiles)
	mux.HandleFunc("/api/refresh-viewport", s.handleRefreshViewport)
	mux.HandleFunc("/api/geocode", s.handleGeocode)
	mux.HandleFunc("/api/reverse-geocode", s.handleReverseGeocode)
	mux.HandleFunc("/static/config.js", s.handleConfigJS)
	mux.Handle("/static/", http.StripPrefix("/static/", http.FileServerFS(staticSubFS())))
	return mux
}

type buildServer struct {
	center      geocode.Result
	overpassURL string
	valhallaURL string
	cacheDir    string
	tileSize    float64
	fetchDelay  string
	geocoder    *geocode.Client // nil means the package default (tests)
	tileURL     string
	tileAttrib  string
	tileReady   chan quality.Tile
	broker      *sseBroker
	hosted      bool    // set by hostedHandler; tells the editor page it is served behind sign-in
	sharer      *sharer // hosted only; nil when sharing is not configured
	publicURL   string  // hosted only; origin used in share links

	// sessionCheck is set only in hosted mode. It returns an error once the
	// caller's session has ended, and an open segments stream calls it every
	// streamRecheck. Nil means local mode: no check, streams stay open.
	sessionCheck  func(*http.Request) error
	streamRecheck time.Duration // zero means streamRecheckDefault

	// shutdown is closed when the server begins graceful shutdown, so open
	// streams end first. Nil (local mode) never fires.
	shutdown chan struct{}

	// tiles is lazily built from the fields above on first use (see
	// tileSet()) so tests that construct a buildServer{} literal directly
	// need not know about quality.TileSet. Once built it is reused for the
	// life of the server so in-flight/failed bookkeeping persists.
	tiles     *quality.TileSet
	tilesOnce sync.Once

	// scoreCache is built once so its in-memory LRU persists across requests.
	scoreCache     *quality.ScoreCache
	scoreCacheOnce sync.Once
}

// tileSet returns this server's quality.TileSet, building it on first use
// from cacheDir/tileSize/overpassURL/fetchDelay/tileReady. The TileCache it
// wraps is constructed once, with Precision stated in exactly one place
// (quality.NewTileSet). Safe for concurrent use: the build server's handlers
// and runTileSSEBroadcaster all call this from their own goroutines.
func (s *buildServer) tileSet() *quality.TileSet {
	s.tilesOnce.Do(func() {
		var fetchDelay time.Duration
		if s.fetchDelay != "" {
			if d, err := time.ParseDuration(s.fetchDelay); err == nil {
				fetchDelay = d
			}
		}
		s.tiles = quality.NewTileSet(quality.TileSetConfig{
			CacheDir:    s.cacheDir,
			TileSize:    s.tileSize,
			OverpassURL: s.overpassURL,
			FetchDelay:  fetchDelay,
			TileReady:   s.tileReady,
		})
	})
	return s.tiles
}

type sseBroker struct {
	subscribeCh   chan chan []byte
	unsubscribeCh chan chan []byte
	broadcastCh   chan []byte
}

func newSSEBroker() *sseBroker {
	return &sseBroker{
		subscribeCh:   make(chan chan []byte, 8),
		unsubscribeCh: make(chan chan []byte, 8),
		broadcastCh:   make(chan []byte, 64),
	}
}

func (b *sseBroker) run() {
	clients := make(map[chan []byte]struct{})
	for {
		select {
		case ch := <-b.subscribeCh:
			clients[ch] = struct{}{}
		case ch := <-b.unsubscribeCh:
			delete(clients, ch)
		case msg := <-b.broadcastCh:
			for ch := range clients {
				select {
				case ch <- msg:
				default: // slow client; drop
				}
			}
		}
	}
}

func (b *sseBroker) subscribe() chan []byte {
	ch := make(chan []byte, 8)
	b.subscribeCh <- ch
	return ch
}

func (b *sseBroker) unsubscribe(ch chan []byte) {
	b.unsubscribeCh <- ch
}

func (b *sseBroker) broadcast(msg []byte) {
	select {
	case b.broadcastCh <- msg:
	default:
	}
}

// tileScorer builds a quality.TileScorer backed by this server's TileSet's raw
// tile cache and a score cache sibling directory, matching the layout used by
// the CLI's scoring pipeline (main.go).
func (s *buildServer) tileScorer() *quality.TileScorer {
	s.scoreCacheOnce.Do(func() {
		scoreCacheDir := filepath.Join(filepath.Dir(s.cacheDir), "scores")
		s.scoreCache = &quality.ScoreCache{Dir: scoreCacheDir, Precision: tileScoreCachePrecision}
	})
	return &quality.TileScorer{
		TileCache:  s.tileSet().Cache,
		ScoreCache: s.scoreCache,
	}
}

// tileScoreCachePrecision matches quality's tileCachePrecision so the raw
// tile cache and score cache agree on coordinate-formatting precision.
const tileScoreCachePrecision = 3

// jsString returns v (or def when empty) as a JSON string literal that is safe
// inside an inline <script>: json.Marshal escapes <, > and &.
func jsString(v, def string) string {
	if v == "" {
		v = def
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func staticSubFS() fs.FS {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(err)
	}
	return sub
}

// configJS is the script that sets window.TWISTY_CONFIG for the editor page.
func (s *buildServer) configJS() string {
	return fmt.Sprintf(
		"window.TWISTY_CONFIG={lat:%.6f,lon:%.6f,scorePerKmMax:%g,scoreMax:%g,hosted:%t,tileUrl:%s,tileAttribution:%s};",
		s.center.Lat, s.center.Lon, quality.DefaultMaxCurvaturePerKm, quality.DefaultMaxCurvature, s.hosted,
		jsString(s.tileURL, DefaultTileURL), jsString(s.tileAttrib, DefaultTileAttribution),
	)
}

func (s *buildServer) handleConfigJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	_, _ = w.Write([]byte(s.configJS()))
}

func (s *buildServer) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" && !(s.hosted && (r.URL.Path == "/app" || strings.HasPrefix(r.URL.Path, "/r/"))) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// The hosted CSP forbids inline scripts, so hosted pages reference the
	// scripts under /static/ instead of inlining them.
	var debugSnippet, scripts string
	if s.hosted {
		scripts = `<script src="/static/config.js"></script>
<script src="/static/statusManager.js"></script>
<script src="/static/build.js"></script>
<script src="/static/bindings.js"></script>`
	} else {
		if r.URL.Query().Get("debug") == "1" {
			debugSnippet = buildHTMLDebugSnippet
		}
		scripts = fmt.Sprintf("<script>%s</script>\n<script>%s</script>\n<script>%s</script>\n<script>%s</script>",
			s.configJS(), statusManagerJS, buildJS, bindingsJS)
	}
	html := fmt.Sprintf(buildHTML, debugSnippet, scripts)
	w.Write([]byte(html))
}

// buildHTMLDebugSnippet is passed as an argument to fmt.Sprintf, not as a
// format string, so literal '%' must NOT be doubled (write '%', not '%%').
const buildHTMLDebugSnippet = `
<div class="row" style="margin-top:4px;">
  <button id="btn-debug-tiles" onclick="toggleDebugTiles()" style="width:100%;background:#374151;color:white;border:none;border-radius:4px;padding:5px 8px;font-size:11px;cursor:pointer;">Show tile grid</button>
</div>
<script>
var debugTileLayer = null;
var debugTilesVisible = false;

function loadDebugTiles() {
  var bbox = getBboxString();
  fetch('/api/debug/tiles?bbox=' + bbox)
    .then(function(r) { return r.json(); })
    .then(function(fc) {
      if (debugTileLayer) { map.removeLayer(debugTileLayer); }
      debugTileLayer = L.geoJSON(fc, {
        style: function(feature) {
          return {
            color: '#1d4ed8',
            weight: 1,
            dashArray: '4,4',
            fillColor: feature.properties.cached ? '#16a34a' : '#9ca3af',
            fillOpacity: 0.15
          };
        },
        onEachFeature: function(feature, layer) {
          layer.bindTooltip(feature.properties.tile, {
            permanent: true,
            direction: 'center',
            className: 'tile-debug-label'
          });
        }
      }).addTo(map);
    })
    .catch(function(err) { console.error('debug tiles:', err); });
}

function toggleDebugTiles() {
  var btn = document.getElementById('btn-debug-tiles');
  debugTilesVisible = !debugTilesVisible;
  if (debugTilesVisible) {
    btn.textContent = 'Hide tile grid';
    loadDebugTiles();
    map.on('moveend zoomend', loadDebugTiles);
  } else {
    btn.textContent = 'Show tile grid';
    map.off('moveend zoomend', loadDebugTiles);
    if (debugTileLayer) { map.removeLayer(debugTileLayer); debugTileLayer = null; }
  }
}
</script>
`

type routeLegRequest struct {
	From coordJSON `json:"from"`
	To   coordJSON `json:"to"`
}

type coordJSON struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

type routeLegResponse struct {
	Points   [][2]float64 `json:"points"`
	Duration float64      `json:"duration"`
	Distance float64      `json:"distance"`
	// SnapFromM and SnapToM are how far (meters) the route's first and last
	// points are from the requested endpoints. Large values mean Valhalla
	// snapped to a distant road, typically because of incomplete tiles.
	SnapFromM float64 `json:"snap_from_m"`
	SnapToM   float64 `json:"snap_to_m"`
}

func (s *buildServer) handleRouteLeg(w http.ResponseWriter, r *http.Request) {
	var req routeLegRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}

	origin := geo.Coord{Lat: req.From.Lat, Lon: req.From.Lon}
	dest := geo.Coord{Lat: req.To.Lat, Lon: req.To.Lon}

	valhallaURL := s.valhallaURL
	if valhallaURL == "" {
		valhallaURL = route.ValhallaBaseURL
	}
	routes, err := route.FetchRoutesFromURL(valhallaURL, origin, dest)
	if err != nil {
		http.Error(w, "routing failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	if len(routes) == 0 {
		http.Error(w, "no route found", http.StatusNotFound)
		return
	}

	best := routes[0]
	points := make([][2]float64, len(best.Points))
	for i, p := range best.Points {
		points[i] = [2]float64{p.Lat, p.Lon}
	}

	resp := routeLegResponse{
		Points:   points,
		Duration: best.Duration,
		Distance: best.Distance,
	}
	if n := len(best.Points); n > 0 {
		resp.SnapFromM = math.Round(geo.Haversine(origin, best.Points[0]))
		resp.SnapToM = math.Round(geo.Haversine(dest, best.Points[n-1]))
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

// healthSnapMaxMeters is the farthest the nearest road may be from the map
// center before routing is considered unhealthy.
const healthSnapMaxMeters = 200

// routingHealth is the result of probing Valhalla near the map center.
type routingHealth struct {
	OK      bool    `json:"ok"`
	Message string  `json:"message"`
	SnapM   float64 `json:"snap_m"`
}

// isLocalURL reports whether rawURL points at this machine, i.e. at the
// container that 'twisty valhalla' manages.
func isLocalURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

// noRoadDataMessage is the health message for a server that returns no edges
// near the map center. Rebuild advice applies only to the local container.
func noRoadDataMessage(name, valhallaURL string) string {
	if !isLocalURL(valhallaURL) {
		return fmt.Sprintf("Routing server has no road data near %s. It is a remote server, so check its tiles directly.", name)
	}
	return fmt.Sprintf("Routing server has no road data near %s. Its tiles may be incomplete; rebuild with 'twisty valhalla clean' then 'twisty valhalla start'.", name)
}

// probeRouting asks Valhalla's /locate for the road nearest the map center and
// reports whether routing looks usable. A server with incomplete tiles
// answers 200 but returns no edges, or edges far from the point.
func probeRouting(valhallaURL string, center geocode.Result) routingHealth {
	if valhallaURL == "" {
		valhallaURL = route.ValhallaBaseURL
	}
	unreachable := func(err error) routingHealth {
		return routingHealth{Message: "Routing server is unreachable: " + err.Error()}
	}

	reqBody, _ := json.Marshal(map[string]any{
		"locations": []map[string]float64{{"lat": center.Lat, "lon": center.Lon}},
		"verbose":   true,
	})
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Post(strings.TrimRight(valhallaURL, "/")+"/locate", "application/json", strings.NewReader(string(reqBody)))
	if err != nil {
		return unreachable(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return unreachable(fmt.Errorf("HTTP %d", resp.StatusCode))
	}
	var locs []struct {
		Edges []struct {
			Distance float64 `json:"distance"`
		} `json:"edges"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&locs); err != nil {
		return unreachable(err)
	}
	if len(locs) == 0 || len(locs[0].Edges) == 0 {
		return routingHealth{Message: noRoadDataMessage(center.DisplayName, valhallaURL)}
	}
	nearest := locs[0].Edges[0].Distance
	for _, e := range locs[0].Edges[1:] {
		nearest = math.Min(nearest, e.Distance)
	}
	if nearest > healthSnapMaxMeters {
		return routingHealth{
			Message: fmt.Sprintf("Nearest road to %s is %.0f m away; routing near the map center may be unreliable.", center.DisplayName, nearest),
			SnapM:   nearest,
		}
	}
	return routingHealth{OK: true, SnapM: nearest}
}

func (s *buildServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]routingHealth{
		"routing": probeRouting(s.valhallaURL, s.center),
	})
}

func tilesForPolyline(points [][2]float64, tileSizeDeg float64) []quality.Tile {
	seen := make(map[[2]int]bool)
	var tiles []quality.Tile

	for _, p := range points {
		lat, lon := p[0], p[1]
		latIdx := int(math.Floor(lat / tileSizeDeg))
		lonIdx := int(math.Floor(lon / tileSizeDeg))
		key := [2]int{latIdx, lonIdx}
		if !seen[key] {
			seen[key] = true
			tiles = append(tiles, quality.Tile{
				South: float64(latIdx) * tileSizeDeg,
				West:  float64(lonIdx) * tileSizeDeg,
				North: float64(latIdx+1) * tileSizeDeg,
				East:  float64(lonIdx+1) * tileSizeDeg,
			})
		}
	}
	return tiles
}

type scoreRequest struct {
	Points [][2]float64 `json:"points"`
}

type scoreResult struct {
	Score      float64
	ScorePerKm float64

	// Work counters for diagnostics; they do not affect the score.
	Checked  int           // ScoredSegments tested against the route polyline
	Matched  int           // ScoredSegments within range of the route
	TileLoad time.Duration // time spent loading/scoring tiles
	Match    time.Duration // time spent in the polyline proximity loop
}

type scoreResponse struct {
	Score        float64 `json:"score"`
	ScorePerKm   float64 `json:"score_per_km"`
	PendingTiles int     `json:"pending_tiles"`
	FailedTiles  int     `json:"failed_tiles"`
}

type viewportScoreRequest struct {
	West  float64 `json:"west"`
	South float64 `json:"south"`
	East  float64 `json:"east"`
	North float64 `json:"north"`
}

const maxViewportTiles = 1024

func (s *buildServer) handleViewportScore(w http.ResponseWriter, r *http.Request) {
	var req viewportScoreRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}

	tiles := s.tilesInBBox(req.West, req.South, req.East, req.North)
	if len(tiles) > maxViewportTiles {
		http.Error(w, "bbox too large", http.StatusBadRequest)
		return
	}

	ensureStart := time.Now()
	status := s.tileSet().Ensure(tiles, false)
	ensureDur := time.Since(ensureStart)
	scoreStart := time.Now()
	sr := s.scoreFromCachedTiles(status.Cached, s.tileScorer(), nil)
	scoreDur := time.Since(scoreStart)

	resp := scoreResponse{
		Score:        sr.Score,
		ScorePerKm:   sr.ScorePerKm,
		PendingTiles: len(status.Pending),
		FailedTiles:  len(status.Failed),
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)

	diag.LogScoreStats("viewport score stats", r, len(tiles), len(status.Cached), len(status.Pending), len(status.Failed),
		diag.ScoreWork{Checked: sr.Checked, Matched: sr.Matched, TileLoad: sr.TileLoad, Match: sr.Match}, ensureDur, scoreDur)
}

func (s *buildServer) handleRefreshViewport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req viewportScoreRequest // reuses {West, South, East, North float64}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}

	tiles := s.tilesInBBox(req.West, req.South, req.East, req.North)

	cleared := 0
	for _, t := range tiles {
		if s.tileSet().ClearCacheAndFailed(t) {
			cleared++
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(struct {
		Cleared int `json:"cleared"`
	}{cleared})
}

func (s *buildServer) handleScore(w http.ResponseWriter, r *http.Request) {
	var req scoreRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}

	if len(req.Points) < 2 {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(scoreResponse{})
		return
	}

	hash := diag.PointsHash(req.Points)
	diag.NoteInflight(r.Context(), fmt.Sprintf("points=%d points_hash=%s", len(req.Points), hash))
	tiles := tilesForPolyline(req.Points, s.tileSize)

	ensureStart := time.Now()
	status := s.tileSet().Ensure(tiles, false)
	ensureDur := time.Since(ensureStart)
	scoreStart := time.Now()
	sr := s.scoreFromCachedTiles(status.Cached, s.tileScorer(), req.Points)
	scoreDur := time.Since(scoreStart)

	resp := scoreResponse{
		Score:        sr.Score,
		ScorePerKm:   sr.ScorePerKm,
		PendingTiles: len(status.Pending),
		FailedTiles:  len(status.Failed),
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)

	diag.LogScoreStats("score stats", r, len(tiles), len(status.Cached), len(status.Pending), len(status.Failed),
		diag.ScoreWork{Checked: sr.Checked, Matched: sr.Matched, TileLoad: sr.TileLoad, Match: sr.Match}, ensureDur, scoreDur, "points", len(req.Points), "points_hash", hash)
}

// routeMatchThresholdM is how close a ScoredSegment must be to the route to count toward its score.
const routeMatchThresholdM = 50

func (s *buildServer) scoreFromCachedTiles(tiles []quality.Tile, scorer *quality.TileScorer, routePoints [][2]float64) scoreResult {
	var totalScore float64
	var totalLength float64
	var checked, matched int
	var tileLoad, match time.Duration

	// Built once per request: the route is checked against every segment of
	// every tile, and a linear scan per segment is what made long routes slow.
	indexStart := time.Now()
	nearRoute := geojson.NewPolylineIndex(routePoints, routeMatchThresholdM)
	match += time.Since(indexStart)

	for _, t := range tiles {
		loadStart := time.Now()
		result, err := scorer.Score(t)
		tileLoad += time.Since(loadStart)
		if err != nil {
			slog.Warn("failed to write score cache", "south", t.South, "west", t.West, "error", err)
		}
		if !result.Found {
			continue
		}

		matchStart := time.Now()
		for _, sw := range result.ScoredWays {
			for _, seg := range sw.Segments {
				mid := geo.Coord{
					Lat: (seg.Start.Lat + seg.End.Lat) / 2,
					Lon: (seg.Start.Lon + seg.End.Lon) / 2,
				}
				checked++
				if len(routePoints) == 0 || nearRoute.Near(mid) {
					matched++
					totalScore += seg.Score
					totalLength += seg.Length
				}
			}
		}
		match += time.Since(matchStart)
	}

	var scorePerKm float64
	if totalLength > 0 {
		scorePerKm = totalScore / (totalLength / 1000.0)
	}
	return scoreResult{
		Score:      totalScore,
		ScorePerKm: scorePerKm,
		Checked:    checked,
		Matched:    matched,
		TileLoad:   tileLoad,
		Match:      match,
	}
}

type exportRequest struct {
	Format    string      `json:"format"`
	Waypoints []coordJSON `json:"waypoints"`
	Legs      []legJSON   `json:"legs"`
}

type legJSON struct {
	Points [][2]float64 `json:"points"`
}

func (s *buildServer) handleExport(w http.ResponseWriter, r *http.Request) {
	// A route must never be kept by a shared cache or proxy.
	w.Header().Set("Cache-Control", "no-store")

	var req exportRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}

	if req.Format != "gpx" && req.Format != "kml" {
		http.Error(w, "unsupported format: "+req.Format, http.StatusBadRequest)
		return
	}

	points := exportPoints(req.Legs)

	switch req.Format {
	case "gpx":
		w.Header().Set("Content-Type", "application/gpx+xml")
		w.Header().Set("Content-Disposition", `attachment; filename="twisty-route.gpx"`)
		if err := writeGPXToWriter(w, points, req.Waypoints); err != nil {
			// Headers already sent; log error and return.
			fmt.Fprintf(os.Stderr, "gpx write error: %v\n", err)
		}
	case "kml":
		w.Header().Set("Content-Type", "application/vnd.google-earth.kml+xml")
		w.Header().Set("Content-Disposition", `attachment; filename="twisty-route.kml"`)
		if err := writeRouteKML(w, points); err != nil {
			fmt.Fprintf(os.Stderr, "kml write error: %v\n", err)
		}
	}
}

// exportPoints concatenates leg points, deduplicating boundary points between legs.
func exportPoints(legs []legJSON) []geo.Coord {
	var points []geo.Coord
	for i, leg := range legs {
		for j, p := range leg.Points {
			if i > 0 && j == 0 {
				// Skip the first point of subsequent legs — it's the same as
				// the last point of the previous leg.
				continue
			}
			points = append(points, geo.Coord{Lat: p[0], Lon: p[1]})
		}
	}
	return points
}

// gpxWaypoint is a local struct for GPX <wpt> elements.
type gpxWaypoint struct {
	Lat  float64 `xml:"lat,attr"`
	Lon  float64 `xml:"lon,attr"`
	Name string  `xml:"name,omitempty"`
}

// gpxTrackPoint is a local struct for GPX <trkpt> elements.
type gpxTrackPoint struct {
	Lat float64 `xml:"lat,attr"`
	Lon float64 `xml:"lon,attr"`
}

type gpxTrackSeg struct {
	Points []gpxTrackPoint `xml:"trkpt"`
}

type gpxTrack struct {
	Name   string      `xml:"name"`
	TrkSeg gpxTrackSeg `xml:"trkseg"`
}

type gpxDoc struct {
	XMLName xml.Name      `xml:"gpx"`
	Version string        `xml:"version,attr"`
	Creator string        `xml:"creator,attr"`
	Xmlns   string        `xml:"xmlns,attr"`
	Wpts    []gpxWaypoint `xml:"wpt"`
	Trk     gpxTrack      `xml:"trk"`
}

func writeGPXToWriter(w io.Writer, points []geo.Coord, waypoints []coordJSON) error {
	if _, err := io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>`+"\n"); err != nil {
		return err
	}

	wpts := make([]gpxWaypoint, len(waypoints))
	for i, wp := range waypoints {
		wpts[i] = gpxWaypoint{Lat: wp.Lat, Lon: wp.Lon}
	}

	trkPts := make([]gpxTrackPoint, len(points))
	for i, p := range points {
		trkPts[i] = gpxTrackPoint{Lat: p.Lat, Lon: p.Lon}
	}

	doc := gpxDoc{
		Version: "1.1",
		Creator: "twisty",
		Xmlns:   "http://www.topografix.com/GPX/1/1",
		Wpts:    wpts,
		Trk: gpxTrack{
			Name:   "twisty-route",
			TrkSeg: gpxTrackSeg{Points: trkPts},
		},
	}

	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return err
	}
	return enc.Flush()
}

// kmlCoordinates is a simple string element for KML coordinates.
type kmlCoordinates struct {
	Value string `xml:",chardata"`
}

type kmlLineString struct {
	Coordinates kmlCoordinates `xml:"coordinates"`
}

type kmlPlacemark struct {
	Name       string        `xml:"name"`
	LineString kmlLineString `xml:"LineString"`
}

type kmlDocument struct {
	Name      string       `xml:"name"`
	Placemark kmlPlacemark `xml:"Placemark"`
}

type kmlDoc struct {
	XMLName  xml.Name    `xml:"kml"`
	Xmlns    string      `xml:"xmlns,attr"`
	Document kmlDocument `xml:"Document"`
}

func writeRouteKML(w io.Writer, points []geo.Coord) error {
	if _, err := io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>`+"\n"); err != nil {
		return err
	}

	var sb strings.Builder
	for i, p := range points {
		if i > 0 {
			sb.WriteByte('\n')
		}
		fmt.Fprintf(&sb, "%f,%f,0", p.Lon, p.Lat)
	}

	doc := kmlDoc{
		Xmlns: "http://www.opengis.net/kml/2.2",
		Document: kmlDocument{
			Name: "twisty-route",
			Placemark: kmlPlacemark{
				Name: "twisty-route",
				LineString: kmlLineString{
					Coordinates: kmlCoordinates{Value: sb.String()},
				},
			},
		},
	}

	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return err
	}
	return enc.Flush()
}

func (s *buildServer) tilesInBBox(west, south, east, north float64) []quality.Tile {
	size := s.tileSize
	if size <= 0 {
		size = 0.1
	}
	seen := make(map[[2]int]bool)
	var tiles []quality.Tile
	latSteps := int(math.Ceil((north-south)/size)) + 1
	lonSteps := int(math.Ceil((east-west)/size)) + 1
	for i := 0; i <= latSteps; i++ {
		for j := 0; j <= lonSteps; j++ {
			lat := south + float64(i)*size
			lon := west + float64(j)*size
			latIdx := int(math.Floor(lat / size))
			lonIdx := int(math.Floor(lon / size))
			key := [2]int{latIdx, lonIdx}
			if seen[key] {
				continue
			}
			seen[key] = true
			tiles = append(tiles, quality.Tile{
				South: float64(latIdx) * size,
				West:  float64(lonIdx) * size,
				North: float64(latIdx+1) * size,
				East:  float64(lonIdx+1) * size,
			})
		}
	}
	return tiles
}

type segmentsResponse struct {
	Type         string            `json:"type"`
	Features     []geojson.Feature `json:"features"`
	PendingTiles int               `json:"pending_tiles"`
	FailedTiles  int               `json:"failed_tiles"`
	EmptyTiles   int               `json:"empty_tiles"`
}

func (s *buildServer) handleSegments(w http.ResponseWriter, r *http.Request) {
	west, south, east, north, err := geojson.ParseBBox(r.URL.Query().Get("bbox"))
	if err != nil {
		http.Error(w, "invalid bbox", http.StatusBadRequest)
		return
	}

	tiles := s.tilesInBBox(west, south, east, north)
	scorer := s.tileScorer()
	status := s.tileSet().Ensure(tiles, true)

	var allCollections []quality.RoadCollection
	var allScoredWays quality.ScoredWays
	for _, t := range status.Cached {
		result, err := scorer.Score(t)
		if err != nil {
			slog.Warn("failed to write score cache", "south", t.South, "west", t.West, "error", err)
		}
		if !result.Found {
			continue
		}
		allCollections = append(allCollections, quality.Aggregate(result.ScoredWays)...)
		allScoredWays = append(allScoredWays, result.ScoredWays...)
	}

	fc := geojson.FromCollections(allCollections, allScoredWays)
	filtered := geojson.FilterByBBox(fc, west, south, east, north)
	resp := segmentsResponse{
		Type:         filtered.Type,
		Features:     filtered.Features,
		PendingTiles: len(status.Pending),
		FailedTiles:  len(status.Failed),
		EmptyTiles:   len(status.Empty),
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

type roadSegmentsResponse struct {
	Type         string                `json:"type"`
	Features     []geojson.RoadFeature `json:"features"`
	PendingTiles int                   `json:"pending_tiles"`
	FailedTiles  int                   `json:"failed_tiles"`
	EmptyTiles   int                   `json:"empty_tiles"`
}

func (s *buildServer) handleRoadSegments(w http.ResponseWriter, r *http.Request) {
	west, south, east, north, err := geojson.ParseBBox(r.URL.Query().Get("bbox"))
	if err != nil {
		http.Error(w, "invalid bbox", http.StatusBadRequest)
		return
	}

	tiles := s.tilesInBBox(west, south, east, north)
	scorer := s.tileScorer()
	status := s.tileSet().Ensure(tiles, true)

	var allCollections []quality.RoadCollection
	for _, tile := range status.Cached {
		result, err := scorer.Score(tile)
		if err != nil {
			slog.Warn("failed to write score cache", "south", tile.South, "west", tile.West, "error", err)
		}
		if !result.Found {
			continue
		}
		allCollections = append(allCollections, quality.Aggregate(result.ScoredWays)...)
	}

	fc := geojson.RoadsFromCollections(allCollections)
	filtered := geojson.FilterRoadsByBBox(fc, west, south, east, north)
	resp := roadSegmentsResponse{
		Type:         filtered.Type,
		Features:     filtered.Features,
		PendingTiles: len(status.Pending),
		FailedTiles:  len(status.Failed),
		EmptyTiles:   len(status.Empty),
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

// streamRecheckDefault is the tick of an open segments stream in hosted mode.
// Every tick sends an SSE comment heartbeat, so an idle stream survives
// proxies that drop quiet connections; every second tick (40 s) also re-checks
// the session.
const streamRecheckDefault = 20 * time.Second

func (s *buildServer) handleSegmentsStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // nginx: do not buffer the stream
	flusher.Flush()

	ch := s.broker.subscribe()
	defer s.broker.unsubscribe(ch)

	// Hosted mode only: one ticker drives a heartbeat on every tick and a
	// session re-check on every second tick, so expiry or revocation closes
	// the stream (YOBR-44). Local mode leaves recheck nil, so that select
	// case never fires.
	var recheck <-chan time.Time
	ticks := 0
	if s.sessionCheck != nil {
		interval := s.streamRecheck
		if interval <= 0 {
			interval = streamRecheckDefault
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		recheck = ticker.C
	}

	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.shutdown:
			return
		case <-recheck:
			ticks++
			if ticks%2 == 0 {
				if err := s.sessionCheck(r); err != nil {
					slog.Info("segments stream closed: session ended", "err", err)
					return
				}
			}
			w.Write([]byte(": keepalive\n\n")) //nolint:errcheck
			flusher.Flush()
		case msg := <-ch:
			w.Write(msg) //nolint:errcheck
			flusher.Flush()
		}
	}
}

func (s *buildServer) runTileSSEBroadcaster() {
	scorer := s.tileScorer()
	for t := range s.tileReady {
		result, err := scorer.Score(t)
		if err != nil {
			slog.Warn("failed to write score cache", "south", t.South, "west", t.West, "error", err)
		}
		if !result.Found {
			continue
		}
		collections := quality.Aggregate(result.ScoredWays)
		fc := geojson.FromCollections(collections, result.ScoredWays)
		payload, err := json.Marshal(fc)
		if err != nil {
			continue
		}
		s.broker.broadcast([]byte("data: " + string(payload) + "\n\n"))
	}
}

func (s *buildServer) handleTiles(w http.ResponseWriter, r *http.Request) {
	west, south, east, north, err := geojson.ParseBBox(r.URL.Query().Get("bbox"))
	if err != nil {
		http.Error(w, "invalid bbox", http.StatusBadRequest)
		return
	}

	tiles := s.tilesInBBox(west, south, east, north)
	s.tileSet().Ensure(tiles, false)

	w.WriteHeader(http.StatusNoContent)
}

func (s *buildServer) handleDebugTiles(w http.ResponseWriter, r *http.Request) {
	west, south, east, north, err := geojson.ParseBBox(r.URL.Query().Get("bbox"))
	if err != nil {
		http.Error(w, "invalid bbox", http.StatusBadRequest)
		return
	}

	tiles := s.tilesInBBox(west, south, east, north)
	cache := s.tileSet().Cache

	type tileProps struct {
		Tile   string `json:"tile"`
		Cached bool   `json:"cached"`
	}
	type tileGeom struct {
		Type        string         `json:"type"`
		Coordinates [][][2]float64 `json:"coordinates"`
	}
	type tileFeature struct {
		Type       string    `json:"type"`
		Geometry   tileGeom  `json:"geometry"`
		Properties tileProps `json:"properties"`
	}
	type tileFC struct {
		Type     string        `json:"type"`
		Features []tileFeature `json:"features"`
	}

	fc := tileFC{Type: "FeatureCollection", Features: make([]tileFeature, 0, len(tiles))}
	for _, t := range tiles {
		ring := [][2]float64{
			{t.West, t.South},
			{t.East, t.South},
			{t.East, t.North},
			{t.West, t.North},
			{t.West, t.South},
		}
		label := fmt.Sprintf("%.3f,%.3f", t.South, t.West)
		fc.Features = append(fc.Features, tileFeature{
			Type:     "Feature",
			Geometry: tileGeom{Type: "Polygon", Coordinates: [][][2]float64{ring}},
			Properties: tileProps{
				Tile:   label,
				Cached: cache.Has(t),
			},
		})
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(fc)
}

func (s *buildServer) geo() *geocode.Client {
	if s.geocoder == nil {
		return geocode.Default
	}
	return s.geocoder
}

// newGeocoder builds the one Nominatim client the server shares, so a single
// limiter covers every geocoding request the process makes.
func newGeocoder(p Params, hosted bool) *geocode.Client {
	bounds := p.GeocodeBounds
	if bounds == "" && hosted {
		bounds = geocode.PennsylvaniaBounds
	}
	ua := "twisty/1.0"
	if p.NominatimContact != "" {
		ua += " (" + p.NominatimContact + ")"
	}
	return &geocode.Client{
		BaseURL:   p.NominatimURL,
		UserAgent: ua,
		Bounds:    bounds,
		Limiter:   geocode.NewLimiter(nominatimInterval),
		Cache:     geocode.NewCache(geocodeCacheTTL, geocodeCacheSize),
	}
}

// tileImgSrc validates a tile URL template and returns the CSP img-src source
// for it, e.g. "https://tile.openstreetmap.org".
func tileImgSrc(tileURL string) (string, error) {
	if tileURL == "" {
		tileURL = DefaultTileURL
	}
	u, err := url.Parse(strings.Replace(tileURL, "{s}", "*", 1))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("--tile-url %q must be an absolute http(s) URL", tileURL)
	}
	for _, v := range []string{"{z}", "{x}", "{y}"} {
		if !strings.Contains(tileURL, v) {
			return "", fmt.Errorf("--tile-url %q must contain %s", tileURL, v)
		}
	}
	return u.Scheme + "://" + u.Host, nil
}

func (s *buildServer) handleGeocode(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	if q == "" {
		http.Error(w, "missing query parameter q", http.StatusBadRequest)
		return
	}

	result, err := s.geo().Geocode(q, "Waypoint")
	if err != nil {
		if strings.Contains(err.Error(), "no results found") {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(struct {
		Lat         float64 `json:"lat"`
		Lon         float64 `json:"lon"`
		DisplayName string  `json:"display_name"`
	}{Lat: result.Lat, Lon: result.Lon, DisplayName: result.DisplayName})
}

func (s *buildServer) handleReverseGeocode(w http.ResponseWriter, r *http.Request) {
	latStr := r.URL.Query().Get("lat")
	lonStr := r.URL.Query().Get("lon")
	if latStr == "" || lonStr == "" {
		http.Error(w, "missing lat or lon parameter", http.StatusBadRequest)
		return
	}

	lat, err := strconv.ParseFloat(latStr, 64)
	if err != nil {
		http.Error(w, "invalid lat", http.StatusBadRequest)
		return
	}
	lon, err := strconv.ParseFloat(lonStr, 64)
	if err != nil {
		http.Error(w, "invalid lon", http.StatusBadRequest)
		return
	}

	result, err := s.geo().ReverseGeocode(lat, lon)
	if err != nil {
		// Graceful fallback — return empty display_name, not an error
		result = geocode.Result{}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(struct {
		DisplayName string `json:"display_name"`
	}{DisplayName: result.DisplayName})
}
