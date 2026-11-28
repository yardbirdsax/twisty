package cli

import "testing"

func TestNewBuildCmd_defaults(t *testing.T) {
	cmd := newBuildCmd()
	if cmd.Use != "build" {
		t.Fatalf("expected Use='build', got %q", cmd.Use)
	}

	f := cmd.Flags()
	port, err := f.GetInt("port")
	if err != nil {
		t.Fatalf("port flag: %v", err)
	}
	if port != 8080 {
		t.Fatalf("expected default port=8080, got %d", port)
	}

	addr, err := f.GetString("address")
	if err != nil {
		t.Fatalf("address flag: %v", err)
	}
	if addr != "" {
		t.Fatalf("expected default address='', got %q", addr)
	}

	overpassURL, err := f.GetString("overpass-url")
	if err != nil {
		t.Fatalf("overpass-url flag: %v", err)
	}
	if overpassURL != "https://overpass-api.de/api/interpreter" {
		t.Fatalf("expected default overpass-url, got %q", overpassURL)
	}
}
