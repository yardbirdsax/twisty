package update

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestUpdate_SharedRegionIsHeadedOncePerRun(t *testing.T) {
	e := newUpdaterEnv(t)
	e.load("valhalla", "north-america/us/vermont", t0, t1)
	e.load("overpass", "north-america/us/vermont", t1, t1)

	rep, err := Update(context.Background(), e.deps(), UpdateOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}

	if len(e.upstream.heads) != 1 {
		t.Errorf("HEADs = %v, want exactly one", e.upstream.heads)
	}
	// Per-service verdicts still differ: valhalla is stale, overpass is current.
	if got := findRegion(t, findService(t, rep, "valhalla"), "north-america/us/vermont"); !got.Changed || got.Reason != "upstream newer" {
		t.Errorf("valhalla verdict = %+v", got)
	}
	if got := findRegion(t, findService(t, rep, "overpass"), "north-america/us/vermont"); got.Changed || got.Reason != "up to date" {
		t.Errorf("overpass verdict = %+v", got)
	}
}

func TestUpdate_FailedSharedCheckIsReportedForBothServices(t *testing.T) {
	e := newUpdaterEnv(t)
	e.load("valhalla", "north-america/us/vermont", t1, t1)
	e.load("overpass", "north-america/us/vermont", t1, t1)
	e.upstream.err["north-america/us/vermont"] = errors.New("boom")

	rep, _ := Update(context.Background(), e.deps(), UpdateOptions{DryRun: true})

	if len(e.upstream.heads) != 1 {
		t.Errorf("HEADs = %v, want exactly one", e.upstream.heads)
	}
	for _, svc := range allServices {
		s := findService(t, rep, svc)
		if s.Outcome != OutcomeFailed || !strings.Contains(s.Detail, "boom") {
			t.Errorf("%s: outcome=%v detail=%q, want failed mentioning boom", svc, s.Outcome, s.Detail)
		}
	}
}
