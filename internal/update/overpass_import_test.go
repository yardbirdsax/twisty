package update

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yardbirdsax/twisty/internal/osmconv"
)

// stubImportCmd replaces docker with `sh -c script`; the script sees the
// streamed XML on stdin.
func stubImportCmd(t *testing.T, script string) {
	t.Helper()
	orig := overpassImportCmd
	overpassImportCmd = func(args ...string) *exec.Cmd { return exec.Command("sh", "-c", script) }
	t.Cleanup(func() { overpassImportCmd = orig })
}

// writeTestCache converts one minimal PBF region into its cache and returns the
// cache path.
func writeTestCache(t *testing.T, dataDir, region string) string {
	t.Helper()
	pbfDir := filepath.Join(dataDir, "pbf")
	if err := os.MkdirAll(pbfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	setupPBFRegion(t, pbfDir, region)
	paths, err := convertStaleRegions([]string{region}, dataDir, pbfDir, osmconv.NoopConvertProgress{}, os.Stderr)
	if err != nil {
		t.Fatalf("convertStaleRegions: %v", err)
	}
	return paths[0]
}

func TestOverpassImportSpec_FlushSize(t *testing.T) {
	args := strings.Join(overpassImportSpec("/x", 4096).dockerRunArgs(false), " ")
	if !strings.Contains(args, "--flush-size=4096") {
		t.Errorf("flush size not passed to update_database: %s", args)
	}
	args = strings.Join(overpassImportSpec("/x", 0).dockerRunArgs(false), " ")
	if strings.Contains(args, "--flush-size") {
		t.Errorf("flush size set when 0: %s", args)
	}
}

func TestImportOverpassDB_StreamsXMLAndMarks(t *testing.T) {
	dataDir := t.TempDir()
	cache := writeTestCache(t, dataDir, "test/region")
	dbDir := filepath.Join(dataDir, "db")
	got := filepath.Join(dataDir, "streamed.xml")
	stubImportCmd(t, "cat > "+got+" && touch ${PWD}/ignored")

	if err := importOverpassDB([]string{cache}, dbDir, 0, nil, os.Stderr); err != nil {
		t.Fatalf("importOverpassDB: %v", err)
	}
	xml, _ := os.ReadFile(got)
	if !strings.Contains(string(xml), "<osm") || !strings.Contains(string(xml), "</osm>") {
		t.Errorf("expected OSM XML on stdin, got %q", xml)
	}
	if !overpassImported(dataDir) {
		t.Error("import not marked")
	}
	if _, err := os.Stat(filepath.Join(dataDir, "merged.osm.bz2")); !os.IsNotExist(err) {
		t.Errorf("merged.osm.bz2 should not be written, err=%v", err)
	}
	if _, err := os.Stat(dbDir + ".importing"); !os.IsNotExist(err) {
		t.Error("import dir left behind")
	}
}

func TestImportOverpassDB_CommandFailureLeavesNothingImported(t *testing.T) {
	dataDir := t.TempDir()
	cache := writeTestCache(t, dataDir, "test/region")
	dbDir := filepath.Join(dataDir, "db")
	os.MkdirAll(dbDir, 0o755)
	os.WriteFile(filepath.Join(dbDir, "old"), nil, 0o644)
	stubImportCmd(t, "exit 3") // dies without reading stdin

	if err := importOverpassDB([]string{cache}, dbDir, 0, nil, os.Stderr); err == nil {
		t.Fatal("expected error when the import command fails")
	}
	if overpassImported(dataDir) {
		t.Error("failed import marked as imported")
	}
	if _, err := os.Stat(filepath.Join(dbDir, "old")); err != nil {
		t.Errorf("existing db was touched: %v", err)
	}
	if _, err := os.Stat(dbDir + ".importing"); !os.IsNotExist(err) {
		t.Error("import dir left behind")
	}
}

func TestImportOverpassDB_WriterFailureFails(t *testing.T) {
	dataDir := t.TempDir()
	dbDir := filepath.Join(dataDir, "db")
	// The command succeeds, but the cache to stream does not exist.
	stubImportCmd(t, "cat >/dev/null")

	err := importOverpassDB([]string{filepath.Join(dataDir, "missing.osm.gz")}, dbDir, 0, nil, os.Stderr)
	if err == nil {
		t.Fatal("expected error when the XML side of the pipe fails")
	}
	if overpassImported(dataDir) {
		t.Error("failed import marked as imported")
	}
}
