// Package server exposes the JSON API and serves the embedded web UI.
package server

import (
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/taoskydrunk/4pmsave/internal/db"
	"github.com/taoskydrunk/4pmsave/internal/downloader"
	"github.com/taoskydrunk/4pmsave/internal/sources"
)

//go:embed web
var webFS embed.FS

type Server struct {
	DB          *db.DB
	Sources     map[string]sources.Source
	Downloads   *downloader.Manager
	CacheTTL    time.Duration
	SearchLimit int
	DownloadDir string
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/config", s.config)
	mux.HandleFunc("GET /api/search", s.search)
	mux.HandleFunc("GET /api/library", s.library)
	mux.HandleFunc("POST /api/items/{id}/save", s.save)
	mux.HandleFunc("GET /api/saves/{id}", s.getSave)
	sub, _ := fs.Sub(webFS, "web")
	mux.Handle("GET /", http.FileServerFS(sub))
	return mux
}

func (s *Server) config(w http.ResponseWriter, r *http.Request) {
	platforms := []string{}
	for p := range s.Sources {
		platforms = append(platforms, p)
	}
	writeJSON(w, http.StatusOK, map[string]any{"platforms": platforms, "download_dir": s.DownloadDir})
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	platform := r.URL.Query().Get("platform")
	if platform == "" {
		platform = "tiktok"
	}
	if q == "" || q == "#" {
		writeErr(w, http.StatusBadRequest, "กรุณาใส่คำค้นหรือ #hashtag")
		return
	}
	src, ok := s.Sources[platform]
	if !ok {
		writeErr(w, http.StatusBadRequest, "ยังไม่รองรับแพลตฟอร์ม "+platform)
		return
	}
	key := strings.ToLower(q)
	ctx := r.Context()
	if r.URL.Query().Get("refresh") != "1" {
		items, ok, err := s.DB.RecentSearch(ctx, platform, key, time.Now().Add(-s.CacheTTL))
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if ok {
			writeJSON(w, http.StatusOK, map[string]any{"items": sortItems(items, r), "cached": true})
			return
		}
	}
	found, err := src.Search(ctx, q, s.SearchLimit)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, sources.ErrNoToken) {
			status = http.StatusPreconditionFailed
		}
		writeErr(w, status, err.Error())
		return
	}
	items, err := s.DB.StoreSearch(ctx, platform, key, found)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": sortItems(items, r), "cached": false})
}

// sortItems reverses the newest-first list when sort=oldest.
func sortItems(items []db.Item, r *http.Request) []db.Item {
	if r.URL.Query().Get("sort") == "oldest" {
		for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
			items[i], items[j] = items[j], items[i]
		}
	}
	return items
}

func (s *Server) library(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	items, err := s.DB.Library(r.Context(), db.LibraryFilter{Hashtag: q.Get("hashtag"), Status: q.Get("status"), Sort: q.Get("sort")})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) save(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad id")
		return
	}
	if _, err := s.DB.GetItem(r.Context(), id); errors.Is(err, db.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "item not found")
		return
	}
	sv, queued, err := s.DB.QueueSave(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if queued {
		s.Downloads.Enqueue(sv.ID)
	}
	writeJSON(w, http.StatusAccepted, sv)
}

func (s *Server) getSave(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad id")
		return
	}
	sv, err := s.DB.GetSave(r.Context(), id)
	if errors.Is(err, db.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "save not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, sv)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("write json: %v", err)
	}
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
