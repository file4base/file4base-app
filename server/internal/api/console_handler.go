package api

import (
	"bytes"
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// consoleFS holds the server console (#200): plain HTML, CSS and JavaScript
// modules, with no build step. The pages talk to /api/v1/server.
//
//go:embed console
var consoleFS embed.FS

// consoleContentSecurityPolicy allows the console's own files and API
// only: no inline script or style, no other origin, no framing.
const consoleContentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; " +
	"connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

// consoleContentTypes are the types of the console's files, set here rather
// than from the host's MIME table, which may lack one.
var consoleContentTypes = map[string]string{
	".html": "text/html; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
	".svg":  "image/svg+xml",
}

// registerConsolePages serves the console at /admin/. Its pages route with
// the URL fragment, so every path under /admin/ is a file or 404.
func registerConsolePages(r chi.Router) {
	files, err := fs.Sub(consoleFS, "console")
	if err != nil {
		panic("file4base: the console is not embedded: " + err.Error())
	}
	redirect := func(w http.ResponseWriter, r *http.Request) {
		setConsoleHeaders(w)
		http.Redirect(w, r, "/admin/", http.StatusMovedPermanently)
	}
	serve := func(w http.ResponseWriter, r *http.Request) {
		serveConsoleFile(w, r, files, chi.URLParam(r, "*"))
	}
	// HEAD too, for uptime probes; ServeContent answers it without a body.
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		r.MethodFunc(method, "/admin", redirect)
		r.MethodFunc(method, "/admin/*", serve)
	}
}

func setConsoleHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", consoleContentSecurityPolicy)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
}

// serveConsoleFile answers one file of the console. Directories are never
// listed; the index is served at /admin/ only.
func serveConsoleFile(w http.ResponseWriter, r *http.Request, files fs.FS, name string) {
	setConsoleHeaders(w)
	if name == "" {
		name = "index.html"
	} else if name == "index.html" {
		http.Redirect(w, r, "/admin/", http.StatusMovedPermanently)
		return
	}
	contentType, known := consoleContentTypes[path.Ext(name)]
	if !known || !fs.ValidPath(name) || strings.HasPrefix(path.Base(name), ".") {
		http.NotFound(w, r)
		return
	}
	data, err := fs.ReadFile(files, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	if name == "index.html" {
		w.Header().Set("Cache-Control", "no-store")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}
