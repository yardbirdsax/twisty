package update

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yardbirdsax/twisty/internal/progress"

	"github.com/yardbirdsax/twisty/internal/osmconv"
)

func concurrentRegions(n int) []string {
	regions := make([]string, n)
	for i := range regions {
		regions[i] = fmt.Sprintf("europe/r%d", i)
	}
	return regions
}

func setupConcurrentFixture(t *testing.T, regions []string) (dataDir, pbfDir string) {
	t.Helper()
	dataDir = t.TempDir()
	pbfDir = filepath.Join(dataDir, "pbf")
	if err := os.MkdirAll(pbfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, r := range regions {
		setupPBFRegion(t, pbfDir, r)
	}
	return dataDir, pbfDir
}

func stubConvertRegion(t *testing.T, workers int, fn func(pbf, cache, meta string, p osmconv.ConvertProgress) error) {
	t.Helper()
	oldFn, oldWorkers := convertRegionToCache, convertWorkers
	convertRegionToCache, convertWorkers = fn, workers
	t.Cleanup(func() { convertRegionToCache, convertWorkers = oldFn, oldWorkers })
}

func TestConvertRegionsIncremental_ConvertsStaleRegionsConcurrentlyBoundedByPool(t *testing.T) {
	const workers = 3
	regions := concurrentRegions(8)
	dataDir, pbfDir := setupConcurrentFixture(t, regions)

	var inFlight, maxInFlight atomic.Int32
	reached := make(chan struct{})
	var once sync.Once
	stubConvertRegion(t, workers, func(pbf, cache, meta string, p osmconv.ConvertProgress) error {
		n := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			m := maxInFlight.Load()
			if n <= m || maxInFlight.CompareAndSwap(m, n) {
				break
			}
		}
		if n == workers {
			once.Do(func() { close(reached) })
		}
		// Hold every worker until the pool is full: this only completes if the
		// regions really run at the same time.
		select {
		case <-reached:
		case <-time.After(5 * time.Second):
			return fmt.Errorf("pool never reached %d concurrent conversions", workers)
		}
		time.Sleep(10 * time.Millisecond)
		return convertSingleRegionToCache(pbf, cache, meta, p)
	})

	if err := convertRegionsIncremental(regions, dataDir, pbfDir, nil, io.Discard); err != nil {
		t.Fatalf("convertRegionsIncremental: %v", err)
	}
	if got := maxInFlight.Load(); got != workers {
		t.Errorf("max concurrent conversions = %d, want %d", got, workers)
	}
}

func TestConvertRegionsIncremental_ConcurrentOutputMatchesSequential(t *testing.T) {
	regions := concurrentRegions(6)

	run := func(workers int) (caches map[string][]byte, merged []byte) {
		dataDir, pbfDir := setupConcurrentFixture(t, regions)
		old := convertWorkers
		convertWorkers = workers
		t.Cleanup(func() { convertWorkers = old })
		if err := convertRegionsIncremental(regions, dataDir, pbfDir, nil, io.Discard); err != nil {
			t.Fatalf("workers=%d: %v", workers, err)
		}
		caches = map[string][]byte{}
		for _, r := range regions {
			b, err := os.ReadFile(filepath.Join(dataDir, "cache", cacheFilename(r)))
			if err != nil {
				t.Fatal(err)
			}
			caches[r] = b
		}
		return caches, decompressBZ2(t, filepath.Join(dataDir, "merged.osm.bz2"))
	}

	seqCaches, seqMerged := run(1)
	conCaches, conMerged := run(4)
	for _, r := range regions {
		if !bytes.Equal(seqCaches[r], conCaches[r]) {
			t.Errorf("region %s cache differs between sequential and concurrent", r)
		}
	}
	if !bytes.Equal(seqMerged, conMerged) {
		t.Error("merged archive differs between sequential and concurrent")
	}
}

func TestConvertRegionsIncremental_FailureNamesRegionAndLeavesNoPartialCache(t *testing.T) {
	regions := concurrentRegions(6)
	dataDir, pbfDir := setupConcurrentFixture(t, regions)
	bad := regions[2]
	if err := os.WriteFile(filepath.Join(pbfDir, pbfFilename(bad)), []byte("not a pbf"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := convertRegionsIncremental(regions, dataDir, pbfDir, nil, io.Discard)
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), bad) {
		t.Errorf("error %q does not name region %s", err, bad)
	}

	cacheDir := filepath.Join(dataDir, "cache")
	if _, statErr := os.Stat(filepath.Join(cacheDir, cacheFilename(bad))); !os.IsNotExist(statErr) {
		t.Errorf("cache for failed region exists (stat err: %v)", statErr)
	}
	entries, _ := os.ReadDir(cacheDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".cache-") {
			t.Errorf("partial temp file left behind: %s", e.Name())
		}
	}
	if _, statErr := os.Stat(filepath.Join(dataDir, "merged.osm.bz2")); !os.IsNotExist(statErr) {
		t.Error("merged archive must not be produced when a region fails")
	}
}

func TestConvertRegionsIncremental_SkipsValidCachedRegionsConcurrently(t *testing.T) {
	regions := concurrentRegions(5)
	dataDir, pbfDir := setupConcurrentFixture(t, regions)
	if err := convertRegionsIncremental(regions, dataDir, pbfDir, nil, io.Discard); err != nil {
		t.Fatal(err)
	}

	// Make one region stale again by dropping its sidecar.
	stale := regions[3]
	os.Remove(filepath.Join(dataDir, "cache", cacheFilename(stale)+".meta.json"))

	var mu sync.Mutex
	var converted []string
	stubConvertRegion(t, 3, func(pbf, cache, meta string, p osmconv.ConvertProgress) error {
		mu.Lock()
		converted = append(converted, filepath.Base(pbf))
		mu.Unlock()
		return convertSingleRegionToCache(pbf, cache, meta, p)
	})
	if err := convertRegionsIncremental(regions, dataDir, pbfDir, nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	if len(converted) != 1 || converted[0] != pbfFilename(stale) {
		t.Errorf("converted = %v, want only %s", converted, pbfFilename(stale))
	}
}

func TestConvertRegionsIncremental_GivesEachConvertingRegionItsOwnProgress(t *testing.T) {
	regions := concurrentRegions(3)
	dataDir, pbfDir := setupConcurrentFixture(t, regions)

	var buf bytes.Buffer
	bar := progress.NewTermConvertBar(&buf)
	if err := convertRegionsIncremental(regions, dataDir, pbfDir, bar, io.Discard); err != nil {
		t.Fatal(err)
	}
	if n := bar.ActiveRegions(); n != 0 {
		t.Errorf("%d regions still shown as active after the stage", n)
	}
}

var _ regionConvertProgress = progress.NewTermConvertBar(nil)
var _ regionConvertProgress = progress.NewLogConvertProgress(nil)

func TestConvertRegionsIncremental_FailedRegionIsRemovedFromProgress(t *testing.T) {
	regions := concurrentRegions(3)
	dataDir, pbfDir := setupConcurrentFixture(t, regions)
	if err := os.WriteFile(filepath.Join(pbfDir, pbfFilename(regions[1])), []byte("not a pbf"), 0o644); err != nil {
		t.Fatal(err)
	}

	bar := progress.NewTermConvertBar(io.Discard)
	if err := convertRegionsIncremental(regions, dataDir, pbfDir, bar, io.Discard); err == nil {
		t.Fatal("expected an error")
	}
	if n := bar.ActiveRegions(); n != 0 {
		t.Errorf("%d regions still shown after the stage failed", n)
	}
}
