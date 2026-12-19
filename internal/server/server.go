// Package server exposes the embedded viewer UI and the JSON API that reads
// eval runs and traces from a local repository.
package server

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed all:dist
var distFiles embed.FS

// New builds the HTTP handler serving the viewer UI and its JSON API.
func New(repository Repository) http.Handler {
	api := &apiServer{repository: repository}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/facets", api.handleFacets)
	mux.HandleFunc("GET /api/runs", api.handleListRuns)
	mux.HandleFunc("GET /api/runs/{id}", api.handleGetRun)
	mux.HandleFunc("GET /api/runs/{id}/cases/{caseName}", api.handleGetCase)
	mux.HandleFunc("GET /api/compare", api.handleCompare)
	mux.HandleFunc("GET /api/traces", api.handleListTraces)
	mux.HandleFunc("GET /api/traces/{id}", api.handleGetTrace)
	mux.HandleFunc("/api/", api.handleNotFound)
	mux.Handle("/", staticHandler())
	return mux
}

func staticHandler() http.Handler {
	dist, err := fs.Sub(distFiles, "dist")
	if err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "viewer assets are unavailable", http.StatusInternalServerError)
		})
	}
	files := http.FileServer(http.FS(dist))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" {
			files.ServeHTTP(w, r)
			return
		}
		if _, err := fs.Stat(dist, path); err == nil {
			files.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(path, "assets/") || strings.HasPrefix(path, "api/") {
			http.NotFound(w, r)
			return
		}
		index, err := fs.ReadFile(dist, "index.html")
		if err != nil {
			http.Error(w, "viewer index is unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(index)
		}
	})
}
