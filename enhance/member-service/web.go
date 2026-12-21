package main

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed web/static/*
var embeddedWeb embed.FS

// serveEmbeddedFile serves a file from the embedded web/static directory.
// Pages are self-contained: member_panel.html only references a few /static/*.js
// files, all of which are embedded together.
func serveEmbeddedFile(w http.ResponseWriter, r *http.Request, name string) {
	if name == "" || strings.Contains(name, "..") {
		http.NotFound(w, r)
		return
	}
	b, err := fs.ReadFile(embeddedWeb, "web/static/"+name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	switch {
	case strings.HasSuffix(name, ".html"):
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	case strings.HasSuffix(name, ".js"):
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	case strings.HasSuffix(name, ".css"):
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	}
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}

// registerWebRoutes makes member service serve its own UI pages, so running
// the binary alone (without OpenList) still shows the member center instead of
// proxying "/" to a dead OpenList backend.
func (s *Server) registerWebRoutes(mux *http.ServeMux) {
	// Root: member center login page.
	// NOTE: do not use "GET /" here — it conflicts with the "/" catch-all in
	// api.go and Go's ServeMux would route "/" to the proxy instead.

	// Standalone pages
	for _, page := range []string{
		"member_panel.html", "register.html", "session_manager.html",
		"download_admin.html", "harmony_admin.html", "sync_admin.html",
	} {
		p := page
		mux.HandleFunc("GET /static/"+p, func(w http.ResponseWriter, r *http.Request) {
			serveEmbeddedFile(w, r, p)
		})
	}
	// Static js/css
	mux.HandleFunc("GET /static/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/static/")
		// strip query string if any (Go 1.22+ mux already strips it)
		if i := strings.IndexAny(name, "?"); i >= 0 {
			name = name[:i]
		}
		serveEmbeddedFile(w, r, name)
	})
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
}
