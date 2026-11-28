package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/yardbirdsax/twisty/internal/update"
)

func TestUpdateCmd_FlagsMapToOptions(t *testing.T) {
	var got update.UpdateOptions
	cmd := newUpdateCmdWith(func(_ context.Context, opts update.UpdateOptions, _ update.UpdateLocations, _ io.Writer) error {
		got = opts
		return nil
	})
	cmd.SetArgs([]string{"--only", "overpass", "--force", "--dry-run", "--in-place"})

	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}

	want := update.UpdateOptions{Only: "overpass", Force: true, DryRun: true, InPlace: true}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("options = %+v, want %+v", got, want)
	}
}

func TestUpdateCmd_DefaultsAreOff(t *testing.T) {
	var got update.UpdateOptions
	cmd := newUpdateCmdWith(func(_ context.Context, opts update.UpdateOptions, _ update.UpdateLocations, _ io.Writer) error {
		got = opts
		return nil
	})
	cmd.SetArgs(nil)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, update.UpdateOptions{}) {
		t.Errorf("options = %+v, want zero value", got)
	}
}

func TestUpdateCmd_RunnerErrorIsReturned(t *testing.T) {
	want := errors.New("boom")
	cmd := newUpdateCmdWith(func(context.Context, update.UpdateOptions, update.UpdateLocations, io.Writer) error { return want })
	cmd.SetArgs(nil)
	if err := cmd.Execute(); !errors.Is(err, want) {
		t.Errorf("err = %v, want %v", err, want)
	}
}

func TestUpdateCmd_RegisteredOnRoot(t *testing.T) {
	found := false
	for _, c := range NewRootCmd("").Commands() {
		if c.Name() == "update" {
			found = true
		}
	}
	if !found {
		t.Error("update command not registered on root")
	}
}

func TestUpdateCmd_DataAndCacheDirFlagsMapToLocations(t *testing.T) {
	var got update.UpdateLocations
	cmd := newUpdateCmdWith(func(_ context.Context, _ update.UpdateOptions, loc update.UpdateLocations, _ io.Writer) error {
		got = loc
		return nil
	})
	cmd.SetArgs([]string{"--data-dir", "/d", "--cache-dir", "/c/overpass"})

	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}

	if want := (update.UpdateLocations{DataDir: "/d", CacheDir: "/c/overpass"}); got != want {
		t.Errorf("locations = %+v, want %+v", got, want)
	}
}

func TestUpdateCmd_VerboseFlagMapsToOptions(t *testing.T) {
	var got update.UpdateOptions
	cmd := newUpdateCmdWith(func(_ context.Context, opts update.UpdateOptions, _ update.UpdateLocations, _ io.Writer) error {
		got = opts
		return nil
	})
	cmd.SetArgs([]string{"--verbose"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, update.UpdateOptions{Verbose: true}) {
		t.Errorf("options = %+v, want only Verbose set", got)
	}
}

func TestUpdateCmd_VerboseFlagIsDocumentedInHelp(t *testing.T) {
	cmd := newUpdateCmdWith(func(context.Context, update.UpdateOptions, update.UpdateLocations, io.Writer) error { return nil })
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--help"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "--verbose") {
		t.Errorf("help does not document --verbose:\n%s", buf.String())
	}
}

func TestBackfillCmd_HonoursDataDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	data := t.TempDir()
	if err := os.MkdirAll(filepath.Join(data, "valhalla"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "valhalla", ".regions"), []byte("europe/malta"), 0o644); err != nil {
		t.Fatal(err)
	}
	pbfDir := filepath.Join(home, ".twisty", "pbf") // the default, never moved by --data-dir
	if err := os.MkdirAll(pbfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pbfDir, "europe_malta-latest.osm.pbf"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := newUpdateCmd()
	cmd.SetArgs([]string{"backfill-stamps", "--data-dir", data})
	var stderr bytes.Buffer
	cmd.SetErr(&stderr)

	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(stderr.String(), "Seeded stamp for europe/malta") {
		t.Error("backfill did not read the region list under --data-dir")
	}
}
