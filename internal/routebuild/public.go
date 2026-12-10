package routebuild

import (
	"embed"
	"net/http"
)

// siteFS holds the pre-built public pages: the landing page at / and the docs
// under /docs/. They are served from memory with no session, no database and
// a cacheable response.
//
//go:embed site
var siteFS embed.FS

// publicCacheControl lets browsers and the CDN reuse the static pages.
const publicCacheControl = "public, max-age=300"

func servePublicFile(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", publicCacheControl)
		http.ServeFileFS(w, r, siteFS, name)
	}
}

// handleLanding serves the public landing page at exactly "/".
var handleLanding = servePublicFile("site/index.html")

// handleDocs serves the public docs index at /docs/.
var handleDocs = servePublicFile("site/docs/index.html")
