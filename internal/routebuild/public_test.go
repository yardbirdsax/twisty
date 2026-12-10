package routebuild

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLandingPage(t *testing.T) {
	rec := httptest.NewRecorder()
	handleLanding(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if rec.Header().Get("Cache-Control") != publicCacheControl {
		t.Errorf("Cache-Control = %q, want %q", rec.Header().Get("Cache-Control"), publicCacheControl)
	}
	body := rec.Body.String()
	for _, want := range []string{`href="/app"`, `href="/docs/"`, `name="viewport"`} {
		if !strings.Contains(body, want) {
			t.Errorf("landing page is missing %s", want)
		}
	}
	// The page is served to signed-out visitors, so it must not depend on
	// /static/ (session-only) or on scripts.
	for _, banned := range []string{`/static/`, `<script`} {
		if strings.Contains(body, banned) {
			t.Errorf("landing page must not contain %s", banned)
		}
	}
	if len(body) > 150_000 {
		t.Errorf("landing page is %d bytes, want it to stay light", len(body))
	}
}

// TestBuildPageLinksToDocs checks the app shows a link to the public docs.
func TestBuildPageLinksToDocs(t *testing.T) {
	if !strings.Contains(buildHTML, `href="/docs/"`) || !strings.Contains(buildJS, "link-docs") {
		t.Error("app page is missing the Docs link")
	}
}
