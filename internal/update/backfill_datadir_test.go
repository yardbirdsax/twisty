package update

import (
	"os"
	"path/filepath"
	"testing"
)

// The original assertion of cli's TestBackfillCmd_HonoursDataDir, kept here
// where readServiceStamp is visible; the cli test covers the flag wiring.
func TestBackfill_HonoursDataDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	data := t.TempDir()
	writeLoadedRegions(t, filepath.Join(data, "valhalla"), "europe/malta")
	pbfDir := resolvePBFDir("")
	if err := os.MkdirAll(pbfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pbfDir, pbfFilename("europe/malta")), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := BackfillUpstreamStamps(DataRootFor(UpdateLocations{DataDir: data})); err != nil {
		t.Fatal(err)
	}

	if _, ok := readServiceStamp(pbfDir, ServiceValhalla, "europe/malta"); !ok {
		t.Error("backfill did not read the region list under --data-dir")
	}
}
