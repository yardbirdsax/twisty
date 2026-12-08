package cli

import (
	"strings"
	"testing"

	"github.com/yardbirdsax/twisty/internal/routebuild"
)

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

func TestBuildCmd_hostedFlagsFailClosed(t *testing.T) {
	cmd := newBuildCmd()
	cmd.SetArgs([]string{"--address", "x", "--hosted"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "--public-url") {
		t.Fatalf("hosted with no config: err = %v, want a missing-flag error", err)
	}
}

// A leftover hosted secret in the environment must not make a plain local
// build look hosted (Run rejects hosted settings without --hosted).
func TestApplyHostedEnv(t *testing.T) {
	t.Setenv("TWISTY_OIDC_CLIENT_SECRET", "s")
	t.Setenv("TWISTY_OIDC_COOKIE_KEY", "k")
	t.Setenv("TWISTY_OIDC_ACCOUNT_KEY", "a")

	plain := routebuild.Params{Address: "x"}
	applyHostedEnv(&plain)
	if plain.OIDCClientSecret != "" || plain.CookieKey != "" || plain.AccountKey != "" {
		t.Fatalf("plain build read hosted env: %+v", plain)
	}

	hosted := routebuild.Params{Address: "x", Hosted: true}
	applyHostedEnv(&hosted)
	if hosted.OIDCClientSecret != "s" || hosted.CookieKey != "k" || hosted.AccountKey != "a" {
		t.Fatalf("hosted build ignored env: %+v", hosted)
	}

	flag := routebuild.Params{Hosted: true, OIDCClientSecret: "flag"}
	applyHostedEnv(&flag)
	if flag.OIDCClientSecret != "flag" {
		t.Fatalf("env overrode an explicit flag: %+v", flag)
	}
}
