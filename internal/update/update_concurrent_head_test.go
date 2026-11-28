package update

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// slowUpstream delays each HEAD and tracks how many are in flight.
type slowUpstream struct {
	*fakeUpstream
	delay    time.Duration
	inflight atomic.Int32
	peak     atomic.Int32
	calls    atomic.Int32
	mu       sync.Mutex
}

func (s *slowUpstream) Head(ctx context.Context, region string) (UpstreamInfo, error) {
	s.calls.Add(1)
	n := s.inflight.Add(1)
	defer s.inflight.Add(-1)
	for {
		p := s.peak.Load()
		if n <= p || s.peak.CompareAndSwap(p, n) {
			break
		}
	}
	select {
	case <-time.After(s.delay):
	case <-ctx.Done():
		return UpstreamInfo{}, ctx.Err()
	}
	return UpstreamInfo{LastModified: t1, ContentLength: 1}, nil
}

func loadMany(e *updaterEnv, n int) []string {
	var regions []string
	for i := 0; i < n; i++ {
		r := fmt.Sprintf("europe/r%02d", i)
		regions = append(regions, r)
		e.load("valhalla", r, t1, t1)
	}
	return regions
}

func TestUpdate_HeadsRunConcurrentlyWithCapAndStableOrder(t *testing.T) {
	e := newUpdaterEnv(t)
	regions := loadMany(e, 12)
	su := &slowUpstream{fakeUpstream: e.upstream, delay: 100 * time.Millisecond}
	deps := e.deps()
	deps.Upstream = su

	start := time.Now()
	rep, err := Update(context.Background(), deps, UpdateOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)

	if elapsed >= 600*time.Millisecond { // serial would be 1.2s
		t.Errorf("took %v, want well below 12 x 100ms", elapsed)
	}
	if p := su.peak.Load(); p < 2 || p > int32(maxConcurrentHeads) {
		t.Errorf("peak in flight = %d, want between 2 and %d", p, maxConcurrentHeads)
	}
	got := findService(t, rep, "valhalla").Regions
	for i, r := range regions {
		if got[i].Region != r {
			t.Fatalf("order[%d] = %s, want %s", i, got[i].Region, r)
		}
	}
}

func TestUpdate_CancelStopsOutstandingHeads(t *testing.T) {
	e := newUpdaterEnv(t)
	loadMany(e, 12)
	su := &slowUpstream{fakeUpstream: e.upstream, delay: 5 * time.Second}
	deps := e.deps()
	deps.Upstream = su
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()

	start := time.Now()
	Update(ctx, deps, UpdateOptions{DryRun: true})

	if time.Since(start) > 2*time.Second {
		t.Errorf("took %v after cancel", time.Since(start))
	}
	if c := su.calls.Load(); c > int32(maxConcurrentHeads) {
		t.Errorf("%d HEADs started, want at most %d (rest skipped after cancel)", c, maxConcurrentHeads)
	}
}
