package routebuild

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestDocsPagesRenderWithNav(t *testing.T) {
	if len(docPages) < 3 || docPages[0].Slug != "getting-started" {
		t.Fatalf("docPages = %v, want getting-started first", docPages)
	}
	for _, p := range docPages {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/docs/"+p.Slug, nil)
		req.SetPathValue("page", p.Slug)
		handleDocs(rec, req)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, "<h1>"+p.Title+"</h1>") {
			t.Errorf("%s: %d, missing rendered title %q", p.Slug, rec.Code, p.Title)
		}
		if !strings.Contains(body, `class="current"`) {
			t.Errorf("%s: no current nav entry", p.Slug)
		}
	}
}

// TestDocsLinksResolve fails on a dead /docs link in any page.
func TestDocsLinksResolve(t *testing.T) {
	link := regexp.MustCompile(`href="(/docs/[^"#]+)"`)
	for _, p := range docPages {
		for _, m := range link.FindAllStringSubmatch(string(p.body), -1) {
			if _, ok := docHTML[strings.TrimPrefix(m[1], "/docs/")]; !ok {
				t.Errorf("%s links to missing page %s", p.Slug, m[1])
			}
		}
	}
}

// TestDocsHeaderLinksToLandingAndApp keeps the docs header pointing at the
// landing page and the app.
func TestDocsHeaderLinksToLandingAndApp(t *testing.T) {
	rec := httptest.NewRecorder()
	handleDocs(rec, httptest.NewRequest("GET", "/docs/", nil))
	for _, want := range []string{`href="/"`, `href="/app"`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("docs header is missing %s", want)
		}
	}
}
