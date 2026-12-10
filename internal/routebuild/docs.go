package routebuild

import (
	"bytes"
	"embed"
	"fmt"
	"html/template"
	"net/http"
	"path"
	"strings"

	"github.com/yuin/goldmark"
)

// docsFS holds the end-user docs. Adding a page means adding a Markdown file
// named NN-slug.md: NN orders the navigation, slug is the URL (/docs/slug),
// and the first "# " heading is the page title.
//
//go:embed docs/*.md
var docsFS embed.FS

type docNav struct {
	Title, Path string
	Current     bool
}

type docPage struct {
	Slug, Title string
	body        template.HTML
}

var docTemplate = template.Must(template.New("doc").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} · Twisty docs</title>
<style>
  body { margin: 0; font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif; color: #374151; line-height: 1.6; }
  header { border-bottom: 1px solid #e5e7eb; padding: 12px 20px; display: flex; gap: 20px; align-items: baseline; }
  header a { color: #2563eb; text-decoration: none; }
  header .brand { font-weight: bold; color: #111827; }
  .layout { display: flex; flex-wrap: wrap; max-width: 960px; margin: 0 auto; padding: 0 20px; }
  nav { flex: 0 0 200px; padding: 24px 24px 24px 0; }
  nav a { display: block; padding: 4px 8px; border-radius: 4px; color: #374151; text-decoration: none; font-size: 14px; }
  nav a.current { background: #f0f9ff; color: #2563eb; font-weight: bold; }
  main { flex: 1 1 400px; min-width: 0; padding-bottom: 48px; }
  h1, h2 { color: #111827; }
  a { color: #2563eb; }
  code { background: #f9fafb; border: 1px solid #e5e7eb; border-radius: 4px; padding: 0 4px; font-size: 90%; }
</style>
</head>
<body>
<header><a class="brand" href="/">Twisty</a><a href="/docs/">Docs</a><a href="/app">Open app</a></header>
<div class="layout">
<nav>{{range .Nav}}<a href="{{.Path}}"{{if .Current}} class="current"{{end}}>{{.Title}}</a>{{end}}</nav>
<main>{{.Body}}</main>
</div>
</body>
</html>
`))

// docPages are rendered once at startup, in navigation order.
var docPages = mustLoadDocs()

func mustLoadDocs() []docPage {
	pages, err := loadDocs(docsFS)
	if err != nil {
		panic(err)
	}
	return pages
}

func loadDocs(fsys embed.FS) ([]docPage, error) {
	entries, err := fsys.ReadDir("docs")
	if err != nil {
		return nil, err
	}
	// ReadDir returns entries sorted by name, which is the navigation order.
	var pages []docPage
	for _, e := range entries {
		src, err := fsys.ReadFile(path.Join("docs", e.Name()))
		if err != nil {
			return nil, err
		}
		name := strings.TrimSuffix(e.Name(), ".md")
		_, slug, ok := strings.Cut(name, "-")
		if !ok {
			return nil, fmt.Errorf("docs/%s: name must be NN-slug.md", e.Name())
		}
		firstLine, _, _ := strings.Cut(string(src), "\n")
		title, ok := strings.CutPrefix(firstLine, "# ")
		if !ok {
			return nil, fmt.Errorf("docs/%s: first line must be a \"# \" title", e.Name())
		}
		var body bytes.Buffer
		if err := goldmark.Convert(src, &body); err != nil {
			return nil, fmt.Errorf("docs/%s: %w", e.Name(), err)
		}
		pages = append(pages, docPage{Slug: slug, Title: title, body: template.HTML(body.String())})
	}
	return pages, nil
}

// renderDoc renders one page, with the navigation marking it current.
func renderDoc(pages []docPage, current int) ([]byte, error) {
	nav := make([]docNav, len(pages))
	for i, p := range pages {
		nav[i] = docNav{Title: p.Title, Path: "/docs/" + p.Slug, Current: i == current}
	}
	var out bytes.Buffer
	err := docTemplate.Execute(&out, map[string]any{
		"Title": pages[current].Title, "Nav": nav, "Body": pages[current].body,
	})
	return out.Bytes(), err
}

// docHTML maps a slug to its rendered page; "" is the first page, for /docs/.
var docHTML = mustRenderDocs(docPages)

func mustRenderDocs(pages []docPage) map[string][]byte {
	out := map[string][]byte{}
	for i, p := range pages {
		b, err := renderDoc(pages, i)
		if err != nil {
			panic(err)
		}
		out[p.Slug] = b
		if i == 0 {
			out[""] = b
		}
	}
	return out
}

// handleDocs serves a public docs page: /docs, /docs/ and /docs/{page}.
func handleDocs(w http.ResponseWriter, r *http.Request) {
	page, ok := docHTML[r.PathValue("page")]
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", publicCacheControl)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(page)
}
