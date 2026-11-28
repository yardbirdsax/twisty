package update

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestDataRootFor_CustomDirs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	root := DataRootFor(UpdateLocations{DataDir: "/d", CacheDir: "/c/overpass"})

	want := DataRoot{
		OverpassDir:   "/d/overpass",
		ValhallaDir:   "/d/valhalla",
		PBFDir:        filepath.Join(home, ".twisty", "pbf"), // as for `start`, never moved by --data-dir
		TileCacheDir:  "/c/overpass",
		ScoreCacheDir: "/c/scores", // beside the tile cache, as `score` derives it
	}
	if root != want {
		t.Errorf("root = %+v\nwant   %+v", root, want)
	}
}

func TestDataRootFor_DefaultsMatchHomeLayout(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	root := DataRootFor(UpdateLocations{})

	tw := filepath.Join(home, ".twisty")
	want := DataRoot{
		OverpassDir:   filepath.Join(tw, "overpass"),
		ValhallaDir:   filepath.Join(tw, "valhalla"),
		PBFDir:        filepath.Join(tw, "pbf"),
		TileCacheDir:  filepath.Join(tw, "cache", "overpass"),
		ScoreCacheDir: filepath.Join(tw, "cache", "scores"),
	}
	if root != want {
		t.Errorf("root = %+v\nwant   %+v", root, want)
	}
}

// The full-run wiring: the production deps are built from the locations.
func TestProductionUpdateDepsAt_UsesLocations(t *testing.T) {
	deps := productionUpdateDepsAt(UpdateLocations{DataDir: "/d", CacheDir: "/c/overpass"})
	if !reflect.DeepEqual(deps.Root, DataRootFor(UpdateLocations{DataDir: "/d", CacheDir: "/c/overpass"})) {
		t.Errorf("root = %+v", deps.Root)
	}
	if deps.Clock == nil || deps.Clock().Sub(time.Now()) > time.Minute {
		t.Error("clock not wired")
	}
}
