package update

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/yardbirdsax/twisty/internal/progress"
	"github.com/yardbirdsax/twisty/internal/osmconv"
)

// UpdateLocations are the user-chosen directories of `twisty update`; empty
// means the default under ~/.twisty.
type UpdateLocations struct {
	// DataDir is the base directory holding the services' data: Overpass under
	// <DataDir>/overpass and Valhalla under <DataDir>/valhalla, i.e. what the
	// `start` commands' --data-dir would be for each service. The shared PBF
	// directory (and so the update lock) is not moved by it, as for `start`.
	DataDir string
	// CacheDir is the Overpass tile cache directory (as for `score --cache-dir`);
	// the score cache lives beside it in a sibling "scores" directory.
	CacheDir string
}

// Run is the production entry point of `twisty update`: it builds the real
// dependencies for loc and runs the update, writing the report to out.
func Run(ctx context.Context, opts UpdateOptions, loc UpdateLocations, out io.Writer) error {
	deps := productionUpdateDepsAt(loc)
	if opts.Verbose {
		start := time.Now()
		deps.Logf = func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, "[%8.3fs] %s\n", time.Since(start).Seconds(), fmt.Sprintf(format, args...))
		}
	}
	return runUpdateWith(ctx, deps, opts, out)
}

// runUpdateWith runs the update with injected dependencies, writes the report
// and a closing per-service summary to out, and returns a non-nil error if any
// service failed (so the process exits non-zero).
func runUpdateWith(ctx context.Context, deps UpdateDeps, opts UpdateOptions, out io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	rep, err := Update(ctx, deps, opts)
	if err != nil {
		return err
	}
	renderUpdateReport(out, rep, opts)
	renderUpdateSummary(out, rep)
	if rep.Failed() {
		return fmt.Errorf("update failed")
	}
	return nil
}

// renderUpdateSummary lists each service's final outcome, one per line.
func renderUpdateSummary(w io.Writer, rep UpdateReport) {
	fmt.Fprintln(w, "Summary:")
	for _, s := range rep.Services {
		fmt.Fprintf(w, "  %s: %s\n", s.Service, s.Outcome)
	}
}

// DataRootFor resolves where twisty's state lives for the given locations.
func DataRootFor(loc UpdateLocations) DataRoot {
	root := DataRoot{
		OverpassDir: resolveOverpassDataDir(""),
		ValhallaDir: resolveValhallaDataDir(""),
		PBFDir:      resolvePBFDir(""),

		TileCacheDir:  defaultTileCacheDir(),
		ScoreCacheDir: defaultScoreCacheDir(),
	}
	if loc.DataDir != "" {
		root.OverpassDir = filepath.Join(loc.DataDir, "overpass")
		root.ValhallaDir = filepath.Join(loc.DataDir, "valhalla")
	}
	if loc.CacheDir != "" {
		root.TileCacheDir = loc.CacheDir
		root.ScoreCacheDir = filepath.Join(filepath.Dir(loc.CacheDir), "scores")
	}
	return root
}

func productionUpdateDepsAt(loc UpdateLocations) UpdateDeps {
	return UpdateDeps{
		Upstream:         geofabrikUpstream{client: http.DefaultClient},
		Progress:         progress.NewDownloadProgress(os.Stderr),
		Runtime:          dockerRuntime{},
		Root:             DataRootFor(loc),
		Clock:            time.Now,
		FreeSpace:        diskFreeBytes,
		PBFDataTimestamp: readPBFDataTimestamp,
	}
}

// geofabrikUpstream is the production UpstreamClient. baseURL defaults to
// Geofabrik.
type geofabrikUpstream struct {
	client  *http.Client
	baseURL string
	// headTimeout bounds each HEAD request (zero means defaultHeadTimeout).
	// Downloads are not subject to it.
	headTimeout time.Duration
}

// defaultHeadTimeout bounds one upstream HEAD check so a slow or failing
// Geofabrik is reported in seconds rather than minutes.
const defaultHeadTimeout = 10 * time.Second

func (g geofabrikUpstream) url(region string) string {
	base := g.baseURL
	if base == "" {
		base = geofabrikBaseURL
	}
	return geofabrikPBFURL(base, region)
}

func (g geofabrikUpstream) Download(ctx context.Context, region, destPath string, fp progress.FileDownloadProgress) (UpstreamInfo, error) {
	h, date, err := withPreviousDayFallback(g.url(region), func(u string) (http.Header, error) {
		return fetchToFile(ctx, g.client, u, destPath, fp)
	})
	if err != nil {
		return UpstreamInfo{}, err
	}
	lm, err := http.ParseTime(h.Get("Last-Modified"))
	if err != nil {
		// No usable header: the zero time makes the region count as changed
		// again on the next run, the safe direction.
		return UpstreamInfo{FallbackDate: date}, nil
	}
	return UpstreamInfo{LastModified: lm.UTC(), FallbackDate: date}, nil
}

func (g geofabrikUpstream) Head(ctx context.Context, region string) (UpstreamInfo, error) {
	info, date, err := withPreviousDayFallback(g.url(region), func(u string) (UpstreamInfo, error) {
		return g.head(ctx, u)
	})
	info.FallbackDate = date
	return info, err
}

// head issues one bounded HEAD request for url.
func (g geofabrikUpstream) head(ctx context.Context, url string) (UpstreamInfo, error) {
	timeout := g.headTimeout
	if timeout == 0 {
		timeout = defaultHeadTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
	if err != nil {
		return UpstreamInfo{}, err
	}
	resp, err := g.client.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return UpstreamInfo{}, fmt.Errorf("HEAD %s: timed out after %s", url, timeout)
		}
		return UpstreamInfo{}, fmt.Errorf("HEAD %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return UpstreamInfo{}, &statusError{Method: http.MethodHead, URL: resp.Request.URL.String(), Status: resp.Status}
	}
	lm, err := http.ParseTime(resp.Header.Get("Last-Modified"))
	if err != nil {
		return UpstreamInfo{}, fmt.Errorf("HEAD %s: bad Last-Modified %q: %w", url, resp.Header.Get("Last-Modified"), err)
	}
	return UpstreamInfo{LastModified: lm.UTC(), ContentLength: resp.ContentLength}, nil
}

func diskFreeBytes(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}

func readPBFDataTimestamp(path string) (time.Time, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}, false, err
	}
	defer f.Close()
	return osmconv.ReadPBFHeaderTimestamp(f)
}
