package routebuild

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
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

func (sh *sharer) share(ctx context.Context, owner string, points []geo.Coord) (string, error) {
	hash, err := sh.store.Save(ctx, points)
	if err != nil {
		return "", err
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

type shareRequest struct {
	Points [][]float64 `json:"points"`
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
		id, err := s.sharer.share(r.Context(), owner, points)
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

func validCoord(lat, lon float64) bool {
	return !math.IsNaN(lat) && !math.IsNaN(lon) && math.Abs(lat) <= 90 && math.Abs(lon) <= 180
}
