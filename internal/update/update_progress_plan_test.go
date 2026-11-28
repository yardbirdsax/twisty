package update

import (
	"testing"
)

// A download the plan did not foresee still gets its own position, after the
// planned ones, rather than a misleading 1 of 1.
func TestUpdateProgress_UnplannedRegionExtendsThePlan(t *testing.T) {
	rec := &recordingProgress{}
	run := newUpdateRun(UpdateDeps{Progress: rec}, []ServiceReport{{
		Service: ServiceValhalla, Outcome: OutcomeChanged,
		Regions: []RegionStatus{{Region: vermont, Changed: true, ContentLength: 100}},
	}})

	run.startDownload(vermont, "/pbf/vermont.osm.pbf")
	run.startDownload(maine, "/pbf/maine.osm.pbf") // not in the plan

	want := []startCall{
		{name: "/pbf/vermont.osm.pbf", index: 0, total: 1, totalBytes: 100},
		{name: "/pbf/maine.osm.pbf", index: 1, total: 2, totalBytes: -1},
	}
	if len(rec.starts) != 2 || rec.starts[0] != want[0] || rec.starts[1] != want[1] {
		t.Errorf("StartFile calls = %+v, want %+v", rec.starts, want)
	}
}
