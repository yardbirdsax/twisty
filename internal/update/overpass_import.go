package update

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"github.com/yardbirdsax/twisty/internal/osmconv"
)

// overpassImportCmd builds the command that runs the import container; a
// variable so tests can substitute a stand-in for docker.
var overpassImportCmd = func(args ...string) *exec.Cmd {
	return exec.Command("docker", args...)
}

// overpassImportSpec is a one-shot container that reads OSM XML on stdin into
// absDBDir with update_database, the step init_osm3s.sh performs after
// decompressing its .bz2. It then installs the rules, hands the database to the
// overpass user and writes init_done so the serving container skips its own
// import. flushSize 0 leaves update_database's default.
func overpassImportSpec(absDBDir string, flushSize int) ContainerSpec {
	script := "/app/bin/update_database --db-dir=/db/ --compression-method=no --map-compression-method=no"
	if flushSize > 0 {
		script += " --flush-size=" + strconv.Itoa(flushSize)
	}
	script += " && cp -r /app/etc/rules /db/ && chown -R overpass:overpass /db && touch /db/init_done"
	return ContainerSpec{
		Image:      overpassImage,
		Mounts:     []Mount{{Host: absDBDir, Container: "/db"}},
		Entrypoint: "sh",
		Command:    []string{"-c", script},
		Stdin:      true,
	}
}

// importOverpassDB streams the merged region caches as OSM XML into an
// update_database container writing to dbDir. The import goes into a sibling
// directory that replaces dbDir only on success, so a failure on either side of
// the pipe leaves dbDir as it was and nothing marked as imported.
func importOverpassDB(cachePaths []string, dbDir string, flushSize int, progress osmconv.ConvertProgress, stderr io.Writer) error {
	importDir := dbDir + ".importing"
	if err := os.RemoveAll(importDir); err != nil {
		return fmt.Errorf("removing stale import dir: %w", err)
	}
	if err := os.MkdirAll(importDir, 0o755); err != nil {
		return fmt.Errorf("creating import dir: %w", err)
	}
	absImportDir, err := filepath.Abs(importDir)
	if err != nil {
		return fmt.Errorf("resolving import dir: %w", err)
	}

	fmt.Fprintf(stderr, "Importing %d region cache(s) into %s...\n", len(cachePaths), dbDir)
	cmd := overpassImportCmd(overpassImportSpec(absImportDir, flushSize).dockerRunArgs(false)...)
	cmd.Stdout = stderr
	cmd.Stderr = stderr
	err = streamInto(cmd, func(w io.Writer) error {
		return mergeRegionCachesToXML(cachePaths, w, progress)
	})
	if err == nil {
		err = os.RemoveAll(dbDir)
	}
	if err == nil {
		err = os.Rename(importDir, dbDir)
	}
	if err != nil {
		os.RemoveAll(importDir)
		return fmt.Errorf("importing into overpass: %w", err)
	}
	return markOverpassImported(dbDir)
}

// streamInto runs cmd with write's output on its stdin. Either side failing
// fails the call, like a pipeline under `set -o pipefail`. The command's error
// is reported first: when it dies early, the writer's error is only a broken
// pipe.
func streamInto(cmd *exec.Cmd, write func(io.Writer) error) error {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	writeErr := write(stdin)
	stdin.Close()
	if cmdErr := cmd.Wait(); cmdErr != nil {
		return fmt.Errorf("import command: %w", cmdErr)
	}
	return writeErr
}
