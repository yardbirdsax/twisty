package cli

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/yardbirdsax/twisty/internal/update"
)

// ─── command wiring ──────────────────────────────────────────────────────────

func TestStartAndCleanRefuseWhileUpdateLockHeld(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	pbfDir := filepath.Join(home, ".twisty", "pbf")
	if err := os.MkdirAll(pbfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pbfDir, "update.lock"), []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
		t.Fatal(err)
	}
	// Guard: if the lock is not where UpdateRunning looks, the commands below
	// would really run (and `clean` would delete real data). Stop instead.
	if _, held := update.UpdateRunning(); !held {
		t.Fatalf("lock under HOME %s not seen by UpdateRunning; refusing to run commands", home)
	}

	for name, run := range map[string]func() error{
		"overpass start": func() error {
			c := newOverpassCmd()
			c.SetArgs([]string{"start", "--regions", "x"})
			return c.Execute()
		},
		"overpass clean": func() error { c := newOverpassCmd(); c.SetArgs([]string{"clean"}); return c.Execute() },
		"valhalla start": func() error {
			c := newValhallaCmd()
			c.SetArgs([]string{"start", "--regions", "x"})
			return c.Execute()
		},
		"valhalla clean": func() error { c := newValhallaCmd(); c.SetArgs([]string{"clean"}); return c.Execute() },
	} {
		err := run()
		if err == nil || !strings.Contains(err.Error(), "twisty update is running") {
			t.Errorf("%s: err = %v, want refusal naming the running update", name, err)
		}
	}
}
