package routebuild

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/yardbirdsax/twisty/internal/geo"
	"github.com/yardbirdsax/twisty/internal/hostedauth"
	"github.com/yardbirdsax/twisty/internal/routelink"
	"github.com/yardbirdsax/twisty/internal/routestore"
)

// sharer saves a route and returns the owner's link ID for it.
type sharer struct {
	store   *routestore.Store
	links   *routelink.Links
	limiter *rateLimiter
}

func newSharer(ctx context.Context, bucket, table string) (*sharer, error) {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, err
	}
	return &sharer{
		store:   routestore.New(routestore.NewS3Objects(s3.NewFromConfig(cfg), bucket)),
		links:   &routelink.Links{Table: routelink.NewDynamoTable(dynamodb.NewFromConfig(cfg), table), Now: time.Now},
		limiter: newRateLimiter(shareRateMax, shareRateWindow),
	}, nil
}

// gpxKey is where the routed legs for a route's GPX download are stored.
func gpxKey(hash string) string { return hash + "-gpx" }

// share saves the route and returns the owner's link ID. If legs is not empty
// they are saved too, so the link can serve the same GPX as the export.
func (sh *sharer) share(ctx context.Context, owner string, points []geo.Coord, legs []legJSON) (string, error) {
	hash, err := sh.store.Save(ctx, points)
	if err != nil {
		return "", err
	}
	if len(legs) > 0 {
		body, err := json.Marshal(legs)
		if err != nil {
			return "", err
		}
		if err := sh.store.SaveRaw(ctx, gpxKey(hash), body); err != nil {
			return "", err
		}
	}
	rec, err := sh.links.CreateOrFind(owner, hash)
	if err != nil {
		return "", err
	}
	return rec.ID, nil
}

// maxShareBodyBytes bounds how much of the request is read, so an oversized
// payload is rejected without being buffered. It is well above what fits in
// routestore.MaxCompressedBytes; that cap is the real limit.
const maxShareBodyBytes = 16 << 20

// load returns the route behind a link ID, or nil if the ID is unknown.
func (sh *sharer) load(ctx context.Context, id string) ([]geo.Coord, error) {
	rec, err := sh.links.Lookup(id)
	if err != nil || rec == nil {
		return nil, err
	}
	points, err := sh.store.Load(ctx, rec.ContentHash)
	if errors.Is(err, routestore.ErrNotFound) {
		return nil, nil
	}
	return points, err
}

// loadLegs returns the routed legs saved for a link ID, or nil if the ID is
// unknown or has no legs.
func (sh *sharer) loadLegs(ctx context.Context, id string) ([]legJSON, error) {
	rec, err := sh.links.Lookup(id)
	if err != nil || rec == nil {
		return nil, err
	}
	body, err := sh.store.LoadRaw(ctx, gpxKey(rec.ContentHash))
	if errors.Is(err, routestore.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var legs []legJSON
	return legs, json.Unmarshal(body, &legs)
}

// shareRequest carries the waypoints, plus the routed legs when the caller
// wants a GPX link.
type shareRequest struct {
	Points [][]float64 `json:"points"`
	Legs   []legJSON   `json:"legs"`
}

type shareResponse struct {
	URL string `json:"url"`
}

// handleShare saves the posted route and returns its /r/<id> link. The hash is
// computed server-side; the response carries only the opaque link ID.
func (s *buildServer) handleShare(auth *hostedauth.Handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if s.sharer == nil {
			http.Error(w, "sharing is not configured", http.StatusServiceUnavailable)
			return
		}
		session, err := auth.Validate(r)
		if err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		owner := auth.AccountID(session)
		if ok, retry := s.sharer.limiter.allow(owner); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(retry.Seconds()))))
			http.Error(w, "too many share requests, try again shortly", http.StatusTooManyRequests)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxShareBodyBytes)
		var req shareRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
			return
		}
		if len(req.Points) == 0 {
			http.Error(w, "route has no points", http.StatusBadRequest)
			return
		}
		points := make([]geo.Coord, len(req.Points))
		for i, p := range req.Points {
			if len(p) != 2 || !validCoord(p[0], p[1]) {
				http.Error(w, "invalid point", http.StatusBadRequest)
				return
			}
			points[i] = geo.Coord{Lat: p[0], Lon: p[1]}
		}
		for _, leg := range req.Legs {
			for _, p := range leg.Points {
				if !validCoord(p[0], p[1]) {
					http.Error(w, "invalid point", http.StatusBadRequest)
					return
				}
			}
		}
		id, err := s.sharer.share(r.Context(), owner, points, req.Legs)
		if errors.Is(err, routestore.ErrTooLarge) {
			http.Error(w, "route is too large to share", http.StatusRequestEntityTooLarge)
			return
		}
		if err != nil {
			slog.Error("share route", "err", err)
			http.Error(w, "could not share route", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(shareResponse{URL: strings.TrimRight(s.publicURL, "/") + "/r/" + id})
	}
}

type routeResponse struct {
	Points [][]float64 `json:"points"`
}

// handleRoute returns the route behind a link ID and nothing else: no owner,
// hash or timestamps.
func (s *buildServer) handleRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	points, ok := s.sharedRoute(w, r)
	if !ok {
		return
	}
	if points == nil {
		http.Error(w, "route not found", http.StatusNotFound)
		return
	}
	resp := routeResponse{Points: make([][]float64, len(points))}
	for i, p := range points {
		resp.Points[i] = []float64{p.Lat, p.Lon}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

// handleSharedGPX serves the shared route as the same GPX the export produces.
// It is public: the link ID is the capability, so no sign-in is needed.
func (s *buildServer) handleSharedGPX(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	points, ok := s.sharedRoute(w, r)
	if !ok {
		return
	}
	var legs []legJSON
	if points != nil {
		var err error
		if legs, err = s.sharer.loadLegs(r.Context(), r.PathValue("id")); err != nil {
			slog.Error("load shared legs", "err", err)
			http.Error(w, "could not load route", http.StatusInternalServerError)
			return
		}
	}
	if len(legs) == 0 {
		http.Error(w, "route not found", http.StatusNotFound)
		return
	}
	waypoints := make([]coordJSON, len(points))
	for i, p := range points {
		waypoints[i] = coordJSON{Lat: p.Lat, Lon: p.Lon}
	}
	w.Header().Set("Content-Type", "application/gpx+xml")
	w.Header().Set("Content-Disposition", `attachment; filename="twisty-route.gpx"`)
	if err := writeGPXToWriter(w, exportPoints(legs), waypoints); err != nil {
		slog.Error("shared gpx write", "err", err)
	}
}

// handleSharedPage serves the editor at /r/<id>, which then fetches the route.
// An unknown ID gets a "this route doesn't exist" page instead.
func (s *buildServer) handleSharedPage(w http.ResponseWriter, r *http.Request) {
	points, ok := s.sharedRoute(w, r)
	if !ok {
		return
	}
	if points == nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, routeNotFoundHTML)
		return
	}
	s.handleIndex(w, r)
}

// sharedRoute loads the route for the {id} path value. It reports ok=false
// after writing an error response; a nil route with ok=true means unknown ID.
func (s *buildServer) sharedRoute(w http.ResponseWriter, r *http.Request) ([]geo.Coord, bool) {
	if s.sharer == nil {
		http.Error(w, "sharing is not configured", http.StatusServiceUnavailable)
		return nil, false
	}
	id := r.PathValue("id")
	if !linkIDPattern.MatchString(id) {
		return nil, true
	}
	points, err := s.sharer.load(r.Context(), id)
	if err != nil {
		slog.Error("load shared route", "err", err)
		http.Error(w, "could not load route", http.StatusInternalServerError)
		return nil, false
	}
	return points, true
}

// linkIDPattern is the shape of a link ID: 22 URL-safe base64 characters.
var linkIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)

const routeNotFoundHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Route not found</title></head>
<body style="font-family:sans-serif;text-align:center;margin-top:20vh">
<h1>This route doesn't exist</h1>
<p><a href="/app">Open the route builder</a></p>
</body></html>`

func validCoord(lat, lon float64) bool {
	return !math.IsNaN(lat) && !math.IsNaN(lon) && math.Abs(lat) <= 90 && math.Abs(lon) <= 180
}
