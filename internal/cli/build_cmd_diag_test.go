package cli

import (
	"testing"

	"github.com/yardbirdsax/twisty/internal/diag"
)

func TestBuildCmd_pprofIsOnByDefaultAndOnLoopback(t *testing.T) {
	f := newBuildCmd().Flags().Lookup("pprof-addr")
	if f == nil {
		t.Fatal("expected a --pprof-addr flag on build")
	}
	if f.DefValue == "" || f.DefValue == "off" {
		t.Errorf("pprof must be on by default, got default %q", f.DefValue)
	}
	if err := diag.RequireLoopback(f.DefValue); err != nil {
		t.Errorf("default pprof address must be loopback: %v", err)
	}
}
