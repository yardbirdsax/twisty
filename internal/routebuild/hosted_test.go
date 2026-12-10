package routebuild

import (
	"bytes"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func validHosted(t *testing.T) Params {
	t.Helper()
	inv := filepath.Join(t.TempDir(), "invites.toml")
	body := "[[invite]]\nemail = \"op@example.com\"\nrole = \"operator\"\n"
	if err := os.WriteFile(inv, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return Params{
		Address:          "somewhere",
		Hosted:           true,
		PublicURL:        "https://twisty.example",
		OIDCClientID:     "id",
		OIDCClientSecret: "secret",
		CookieKey:        base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)),
		AccountKey:       base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{8}, 32)),
		InvitesPath:      inv,
		ListenAddr:       ":8080",
		AdminAddr:        "127.0.0.1:8081",
	}
}

func TestHostedStartupAcceptsCompleteConfig(t *testing.T) {
	if _, err := newHostedRuntime(validHosted(t)); err != nil {
		t.Fatal(err)
	}
}

func TestHostedStartupFailsClosedOnEachMissingFlag(t *testing.T) {
	cases := map[string]func(*Params){
		"--public-url":         func(p *Params) { p.PublicURL = "" },
		"--oidc-client-id":     func(p *Params) { p.OIDCClientID = "" },
		"--oidc-client-secret": func(p *Params) { p.OIDCClientSecret = "" },
		"--oidc-cookie-key":    func(p *Params) { p.CookieKey = "" },
		"--oidc-account-key":   func(p *Params) { p.AccountKey = "" },
		"--invites":            func(p *Params) { p.InvitesPath = "" },
		"--listen":             func(p *Params) { p.ListenAddr = "" },
		"--admin-addr":         func(p *Params) { p.AdminAddr = "" },
	}
	for flag, mutate := range cases {
		t.Run(flag, func(t *testing.T) {
			p := validHosted(t)
			mutate(&p)
			err := Run(p) // must fail before geocoding or listening
			if err == nil || !strings.Contains(err.Error(), flag) {
				t.Fatalf("Run error = %v, want it to name %s", err, flag)
			}
		})
	}
}

func TestHostedStartupRejectsBadConfig(t *testing.T) {
	cases := map[string]func(*Params){
		"empty allowlist": func(p *Params) {
			if err := os.WriteFile(p.InvitesPath, []byte("\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"missing allowlist file": func(p *Params) { p.InvitesPath = filepath.Join(t.TempDir(), "nope.toml") },
		"short cookie key":       func(p *Params) { p.CookieKey = base64.StdEncoding.EncodeToString([]byte("short")) },
		"non-base64 cookie key":  func(p *Params) { p.CookieKey = "!!!" },
		"short account key":      func(p *Params) { p.AccountKey = base64.StdEncoding.EncodeToString([]byte("short")) },
		"non-base64 account key": func(p *Params) { p.AccountKey = "!!!" },
		"http public url":        func(p *Params) { p.PublicURL = "http://twisty.example" },
		"shared listener":        func(p *Params) { p.AdminAddr = p.ListenAddr },
		"bad listen address":     func(p *Params) { p.ListenAddr = "8080" },
		"public admin address":   func(p *Params) { p.AdminAddr = "0.0.0.0:8081" },
		"wildcard admin address": func(p *Params) { p.AdminAddr = ":8081" },
		"lan admin address":      func(p *Params) { p.AdminAddr = "10.0.0.5:8081" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			p := validHosted(t)
			mutate(&p)
			if err := Run(p); err == nil {
				t.Fatal("Run succeeded, want a startup error")
			}
		})
	}
}

// Hosted settings without --hosted must not silently start an open server.
func TestHostedSettingsWithoutHostedFlagRefuse(t *testing.T) {
	p := validHosted(t)
	p.Hosted = false
	err := Run(p)
	if err == nil || !strings.Contains(err.Error(), "--hosted") {
		t.Fatalf("Run error = %v, want it to require --hosted", err)
	}
}

func TestPlainModeNeedsNoHostedConfig(t *testing.T) {
	p := Params{Address: "somewhere", Port: 8080}
	if p.hostedFlagsSet() {
		t.Fatal("zero-value Params must not look hosted")
	}
}

func TestAdminHandlerServesPrivateRoutesOnly(t *testing.T) {
	valhalla := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer valhalla.Close()
	h := (&buildServer{valhallaURL: valhalla.URL}).adminHandler()
	for _, tc := range []struct {
		path string
		want int
	}{
		{"/api/health", http.StatusOK},
		// A small bbox: with none, the handler enumerates tiles for the whole world.
		{"/api/debug/tiles?bbox=-82.1,35.0,-82.0,35.1", http.StatusOK},
		{"/debug/pprof/cmdline", http.StatusOK},
		{"/", http.StatusNotFound},
		{"/api/export", http.StatusNotFound},
		{"/api/refresh-viewport", http.StatusNotFound},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", tc.path, nil))
		if rec.Code != tc.want {
			t.Errorf("admin %s = %d, want %d", tc.path, rec.Code, tc.want)
		}
	}
}

func TestPrivateRoutesUnreachableOnPublicListener(t *testing.T) {
	g := (&buildServer{}).hostedHandler(testAuthHandler(t), nil)
	for _, path := range []string{"/api/health", "/api/debug/tiles", "/debug/pprof/", "/debug/pprof/profile"} {
		for _, accept := range []string{"text/html", "application/json"} {
			req := httptest.NewRequest("GET", path, nil)
			req.Header.Set("Accept", accept)
			rec := httptest.NewRecorder()
			g.ServeHTTP(rec, req)
			if rec.Code == http.StatusOK {
				t.Errorf("public %s served 200", path)
			}
			if strings.Contains(rec.Body.String(), "routing") || strings.Contains(rec.Body.String(), "pprof") {
				t.Errorf("public %s leaked admin content", path)
			}
		}
	}
}

func TestAdminAddrNonLoopbackNeedsExplicitOptIn(t *testing.T) {
	p := validHosted(t)
	p.AdminAddr = "10.0.0.5:8081"
	p.AllowPublicAdmin = true
	if _, err := newHostedRuntime(p); err != nil {
		t.Fatalf("opt-in should permit a private address: %v", err)
	}
	for _, ok := range []string{"127.0.0.1:8081", "localhost:8081", "[::1]:8081"} {
		p := validHosted(t)
		p.AdminAddr = ok
		if _, err := newHostedRuntime(p); err != nil {
			t.Errorf("%s should be allowed by default: %v", ok, err)
		}
	}
}
