package cli

import (
	"os"
	"path/filepath"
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
func TestApplyHostedSecrets(t *testing.T) {
	t.Setenv("TWISTY_OIDC_CLIENT_SECRET", "s")
	t.Setenv("TWISTY_OIDC_COOKIE_KEY", "k")
	t.Setenv("TWISTY_OIDC_ACCOUNT_KEY", "a")

	plain := routebuild.Params{Address: "x"}
	if err := applyHostedSecrets(&plain); err != nil {
		t.Fatal(err)
	}
	if plain.OIDCClientSecret != "" || plain.CookieKey != "" || plain.AccountKey != "" {
		t.Fatalf("plain build read hosted env: %+v", plain)
	}

	hosted := routebuild.Params{Address: "x", Hosted: true}
	if err := applyHostedSecrets(&hosted); err != nil {
		t.Fatal(err)
	}
	if hosted.OIDCClientSecret != "s" || hosted.CookieKey != "k" || hosted.AccountKey != "a" {
		t.Fatalf("hosted build ignored env: %+v", hosted)
	}
}

func TestApplyHostedSecrets_rejectsCommandLine(t *testing.T) {
	p := routebuild.Params{Hosted: true, OIDCClientSecret: "flag"}
	err := applyHostedSecrets(&p)
	if err == nil || !strings.Contains(err.Error(), "--oidc-client-secret") {
		t.Fatalf("err = %v, want a command-line rejection naming the flag", err)
	}
}

func TestApplyHostedSecrets_readsFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	t.Setenv("TWISTY_OIDC_CLIENT_SECRET_FILE", write("secret", "s\n"))
	t.Setenv("TWISTY_OIDC_COOKIE_KEY_FILE", write("cookie", "k\n"))
	t.Setenv("TWISTY_OIDC_ACCOUNT_KEY_FILE", write("account", "a\n"))

	p := routebuild.Params{Hosted: true}
	if err := applyHostedSecrets(&p); err != nil {
		t.Fatal(err)
	}
	if p.OIDCClientSecret != "s" || p.CookieKey != "k" || p.AccountKey != "a" {
		t.Fatalf("file secrets not read and trimmed: %+v", p)
	}
}

func TestApplyHostedSecrets_rejectsEnvAndFile(t *testing.T) {
	t.Setenv("TWISTY_OIDC_CLIENT_SECRET", "s")
	t.Setenv("TWISTY_OIDC_CLIENT_SECRET_FILE", "/nonexistent")
	p := routebuild.Params{Hosted: true}
	if err := applyHostedSecrets(&p); err == nil {
		t.Fatal("want an error when both env and _FILE are set")
	}
}

func TestApplyHostedSecrets_missingFile(t *testing.T) {
	t.Setenv("TWISTY_OIDC_COOKIE_KEY_FILE", filepath.Join(t.TempDir(), "nope"))
	p := routebuild.Params{Hosted: true}
	if err := applyHostedSecrets(&p); err == nil {
		t.Fatal("want an error for an unreadable secret file")
	}
}
