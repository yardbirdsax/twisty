package diag

import (
	"bytes"
	"net"
	"net/http"
	"strings"
	"testing"
)

func TestStartPprof_servesProfilesOnLoopback(t *testing.T) {
	var stderr bytes.Buffer

	addr, stop, err := StartPprof("127.0.0.1:0", &stderr)
	if err != nil {
		t.Fatalf("StartPprof: %v", err)
	}
	defer stop()

	resp, err := http.Get("http://" + addr + "/debug/pprof/goroutine?debug=1")
	if err != nil {
		t.Fatalf("GET goroutine profile: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}
	if !strings.Contains(stderr.String(), "http://"+addr+"/debug/pprof/") {
		t.Errorf("expected the chosen address to be announced on stderr, got %q", stderr.String())
	}
}

func TestStartPprof_fallsBackToFreePortWhenBusy(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	var stderr bytes.Buffer

	addr, stop, err := StartPprof(busy.Addr().String(), &stderr)
	if err != nil {
		t.Fatalf("expected fallback instead of error, got %v", err)
	}
	defer stop()

	if addr == busy.Addr().String() {
		t.Fatalf("expected a different address than the busy one, got %s", addr)
	}
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Errorf("fallback must stay on loopback, got %s", addr)
	}
	resp, err := http.Get("http://" + addr + "/debug/pprof/")
	if err != nil {
		t.Fatalf("fallback server not serving: %v", err)
	}
	resp.Body.Close()
}

func TestStartPprof_offDisablesTheServer(t *testing.T) {
	addr, stop, err := StartPprof("off", &bytes.Buffer{})
	if err != nil {
		t.Fatalf("StartPprof(off): %v", err)
	}
	defer stop()
	if addr != "" {
		t.Errorf("expected no address when disabled, got %q", addr)
	}
}

func TestStartPprof_rejectsNonLoopback(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:6060", ":6060", "192.168.1.5:6060"} {
		if _, _, err := StartPprof(addr, &bytes.Buffer{}); err == nil {
			t.Errorf("expected %q to be rejected: pprof exposes process internals", addr)
		}
	}
}
