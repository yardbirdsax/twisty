package routebuild

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yardbirdsax/twisty/internal/hostedauth"
)

func testHostedAuth(t *testing.T) *hostedauth.Handler {
	t.Helper()
	h, err := hostedauth.New(hostedauth.Config{
		Provider: hostedauth.Provider{
			Name: "fake", Issuer: "https://issuer.example", ClientID: "client",
			ClientSecret: "secret", Scopes: []string{"openid", "email"},
		},
		PublicURL:  "https://twisty.example",
		CookieKey:  bytes.Repeat([]byte{7}, 32),
		AccountKey: bytes.Repeat([]byte{8}, 32),
	})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestHostedSessionNeedsSignIn(t *testing.T) {
	s := &buildServer{}
	h := s.hostedHandler(testHostedAuth(t), nil)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/session", nil))
	if rec.Code != http.StatusUnauthorized || rec.Body.Len() != 0 {
		t.Fatalf("signed out: %d %q, want bare 401", rec.Code, rec.Body.String())
	}
}

func TestEditorPageSaysWhetherItIsHosted(t *testing.T) {
	local := &buildServer{}
	rec := httptest.NewRecorder()
	local.handleIndex(rec, httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(rec.Body.String(), "hosted:false") {
		t.Fatal("local page should set hosted:false in TWISTY_CONFIG")
	}

	hosted := &buildServer{}
	hosted.hostedHandler(testHostedAuth(t), nil)
	rec = httptest.NewRecorder()
	hosted.handleConfigJS(rec, httptest.NewRequest("GET", "/static/config.js", nil))
	if !strings.Contains(rec.Body.String(), "hosted:true") {
		t.Fatal("hosted page should set hosted:true in TWISTY_CONFIG")
	}
}
