// Package server exposes the JSON API and serves the embedded web UI.
package server

import (
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/taoskydrunk/4pmsave/internal/db"
	"github.com/taoskydrunk/4pmsave/internal/sources"
)

//go:embed web
var webFS embed.FS

// Syncer queues watch syncs; *watch.Syncer implements it.
type Syncer interface {
	SyncNow(id int64) bool
	Queued(id int64) bool
}

// Enqueuer starts a save job; *downloader.Manager implements it.
type Enqueuer interface{ Enqueue(saveID int64) }

type Server struct {
	DB        *db.DB
	Platforms []string // searchable: items of these may be in the DB
	// SyncPlatforms can be watched and synced now; nil means all Platforms.
	// A platform drops out when switched off (TIKTOK_ENABLED, FACEBOOK_ENABLED, APIFY_ENABLED).
	SyncPlatforms []string
	// HashtagOnly platforms can only follow a single #hashtag (Instagram's API).
	HashtagOnly []string
	Syncer      Syncer
	Downloads   Enqueuer
	DownloadDir string
	ThumbDir    string
	// InstagramToken reports whether INSTAGRAM_TOKEN is close to expiring;
	// nil when Instagram sync is off.
	InstagramToken interface{ Status() sources.TokenStatus }
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/config", s.config)
	mux.HandleFunc("GET /api/items", s.items)
	mux.HandleFunc("GET /api/items/{id}/thumb", s.thumb)
	mux.HandleFunc("POST /api/items/{id}/save", s.save)
	mux.HandleFunc("POST /api/items/{id}/split", s.splitDup)
	mux.HandleFunc("GET /api/saves/{id}", s.getSave)
	mux.HandleFunc("GET /api/saves/{id}/files", s.listFiles)
	mux.HandleFunc("GET /api/saves/{id}/files/{n}", s.serveFile)
	mux.HandleFunc("POST /api/items/{id}/labels", s.addItemLabel)
	mux.HandleFunc("DELETE /api/items/{id}/labels/{label}", s.removeItemLabel)
	mux.HandleFunc("GET /api/labels", s.listLabels)
	mux.HandleFunc("POST /api/labels", s.createLabel)
	mux.HandleFunc("PATCH /api/labels/{id}", s.renameLabel)
	mux.HandleFunc("DELETE /api/labels/{id}", s.deleteLabel)
	mux.HandleFunc("GET /api/authors", s.authors)
	mux.HandleFunc("GET /api/watches", s.listWatches)
	mux.HandleFunc("POST /api/watches", s.createWatch)
	mux.HandleFunc("PATCH /api/watches/{id}", s.updateWatch)
	mux.HandleFunc("DELETE /api/watches/{id}", s.deleteWatch)
	mux.HandleFunc("POST /api/watches/{id}/sync", s.syncWatch)
	mux.HandleFunc("GET /api/watches/{id}/runs", s.listRuns)
	sub, _ := fs.Sub(webFS, "web")
	mux.Handle("GET /", http.FileServerFS(sub))
	return mux
}

func (s *Server) config(w http.ResponseWriter, r *http.Request) {
	resp := map[string]any{"platforms": s.Platforms, "sync_platforms": s.syncPlatforms(), "download_dir": s.DownloadDir}
	if s.InstagramToken != nil {
		resp["instagram_token"] = s.InstagramToken.Status()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) syncPlatforms() []string {
	if s.SyncPlatforms == nil {
		return s.Platforms
	}
	return s.SyncPlatforms
}

const msgSyncOff = "sync แพลตฟอร์มนี้ปิดอยู่ (ดู TIKTOK_ENABLED / FACEBOOK_ENABLED / INSTAGRAM_ENABLED ใน .env)"

// items searches what earlier syncs stored; it never calls a platform.
func (s *Server) items(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	watchID, _ := strconv.ParseInt(q.Get("watch"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))
	f := db.ItemFilter{
		Query: q.Get("q"), Platform: q.Get("platform"), WatchID: watchID, Status: q.Get("status"),
		OnlyNew: q.Get("new") == "1", Sort: q.Get("sort"), Limit: limit, Author: q.Get("author"),
		SplitDups: q.Get("dups") == "split",
	}
	var err error
	if f.From, err = parseDay(q.Get("from"), 0); err != nil {
		writeErr(w, http.StatusBadRequest, "วันที่เริ่มไม่ถูกต้อง (ใช้ YYYY-MM-DD)")
		return
	}
	if f.To, err = parseDay(q.Get("to"), 1); err != nil { // "to" includes the whole day
		writeErr(w, http.StatusBadRequest, "วันที่สิ้นสุดไม่ถูกต้อง (ใช้ YYYY-MM-DD)")
		return
	}
	switch l := q.Get("label"); l {
	case "":
	case "none":
		f.NoLabel = true
	default:
		if f.LabelID, err = strconv.ParseInt(l, 10, 64); err != nil {
			writeErr(w, http.StatusBadRequest, "bad label")
			return
		}
	}
	items, err := s.DB.Items(r.Context(), f)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	resp := map[string]any{"items": items}
	// tell the UI whether this search is already followed, so it can offer to follow it
	if query := strings.TrimSpace(f.Query); query != "" && f.Platform != "" {
		if wt, err := s.DB.FindWatch(r.Context(), f.Platform, query); err == nil {
			resp["watch"] = s.withQueued(wt)
		}
	} else if query != "" {
		// all platforms: which of them follow this query
		ws, err := s.DB.FindWatches(r.Context(), query)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		out := make([]watchJSON, len(ws))
		for i, wt := range ws {
			out[i] = s.withQueued(wt)
		}
		resp["watches"] = out
	}
	writeJSON(w, http.StatusOK, resp)
}

// splitDup undoes a wrong merge: the item becomes its own card and is never
// merged again.
func (s *Server) splitDup(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.DB.SplitDup(r.Context(), id); errors.Is(err, db.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "item not found")
		return
	} else if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) thumb(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad id")
		return
	}
	it, err := s.DB.GetItem(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "item not found")
		return
	}
	if it.ThumbPath != "" && within(s.ThumbDir, it.ThumbPath) {
		if _, err := os.Stat(it.ThumbPath); err == nil {
			w.Header().Set("Cache-Control", "max-age=86400")
			http.ServeFile(w, r, it.ThumbPath)
			return
		}
	}
	if it.ThumbURL != "" {
		http.Redirect(w, r, it.ThumbURL, http.StatusFound)
		return
	}
	http.NotFound(w, r)
}

type watchJSON struct {
	db.Watch
	Queued bool `json:"queued"`
}

func (s *Server) withQueued(w db.Watch) watchJSON {
	return watchJSON{Watch: w, Queued: s.Syncer != nil && s.Syncer.Queued(w.ID)}
}

func (s *Server) listWatches(w http.ResponseWriter, r *http.Request) {
	ws, err := s.DB.ListWatches(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]watchJSON, len(ws))
	for i, wt := range ws {
		out[i] = s.withQueued(wt)
	}
	writeJSON(w, http.StatusOK, map[string]any{"watches": out})
}

func (s *Server) createWatch(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Platform string `json:"platform"`
		// Platforms follows the query on several platforms at once; an empty
		// list (and no platform) means every platform that can sync.
		Platforms       []string `json:"platforms"`
		Query           string   `json:"query"`
		IntervalMinutes int      `json:"interval_minutes"`
		MaxItems        int      `json:"max_items"`
		Enabled         *bool    `json:"enabled"`
		AutoDownload    bool     `json:"auto_download"`
		AutoMedia       string   `json:"auto_media"`
		AutoMaxAgeDays  int      `json:"auto_max_age_days"`
		SyncNow         bool     `json:"sync_now"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	in.Query = strings.TrimSpace(in.Query)
	if in.Query == "" || in.Query == "#" {
		writeErr(w, http.StatusBadRequest, "กรุณาใส่คำค้นหรือ #hashtag")
		return
	}
	multi := in.Platform == ""
	platforms := in.Platforms
	if !multi {
		platforms = []string{in.Platform}
	} else if len(platforms) == 0 {
		platforms = s.syncPlatforms()
	}
	if !isHashtag(in.Query) {
		kept := slices.DeleteFunc(slices.Clone(platforms), func(p string) bool { return slices.Contains(s.HashtagOnly, p) })
		if len(kept) == 0 {
			writeErr(w, http.StatusBadRequest, strings.Join(platforms, ", ")+" ติดตามได้เฉพาะ #hashtag คำเดียว")
			return
		}
		platforms = kept // following "all" skips the platforms that cannot search words
	}
	for _, p := range platforms {
		if !slices.Contains(s.Platforms, p) {
			writeErr(w, http.StatusBadRequest, "ไม่รองรับแพลตฟอร์ม "+p)
			return
		}
		if !slices.Contains(s.syncPlatforms(), p) {
			writeErr(w, http.StatusConflict, msgSyncOff+": "+p)
			return
		}
	}
	if in.IntervalMinutes == 0 {
		in.IntervalMinutes = 360
	}
	if in.MaxItems == 0 {
		in.MaxItems = 30
	}
	if in.IntervalMinutes < 15 || in.MaxItems < 1 || in.MaxItems > 500 {
		writeErr(w, http.StatusBadRequest, "ความถี่ต้องไม่ต่ำกว่า 15 นาที และจำนวนโพสต์ต้องอยู่ระหว่าง 1–500")
		return
	}
	if in.AutoMedia == "" {
		in.AutoMedia = db.AutoMediaAll
	}
	if msg := checkAutoRules(&in.AutoMedia, &in.AutoMaxAgeDays); msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	enabled := in.Enabled == nil || *in.Enabled
	created := []watchJSON{}
	for _, p := range platforms {
		wt, err := s.DB.CreateWatch(r.Context(), db.Watch{Platform: p, Query: in.Query, IntervalMinutes: in.IntervalMinutes,
			MaxItems: in.MaxItems, Enabled: enabled, AutoDownload: in.AutoDownload,
			AutoMedia: in.AutoMedia, AutoMaxAgeDays: in.AutoMaxAgeDays})
		if errors.Is(err, db.ErrDuplicate) {
			continue // already followed there: keep its own settings
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if in.SyncNow && s.Syncer != nil {
			s.Syncer.SyncNow(wt.ID)
		}
		created = append(created, s.withQueued(wt))
	}
	if len(created) == 0 {
		writeErr(w, http.StatusConflict, "ติดตามคำนี้อยู่แล้ว")
		return
	}
	if !multi {
		writeJSON(w, http.StatusCreated, created[0])
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"watches": created})
}

func (s *Server) updateWatch(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var u db.WatchUpdate
	if err := json.NewDecoder(r.Body).Decode(&u); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if (u.IntervalMinutes != nil && *u.IntervalMinutes < 15) || (u.MaxItems != nil && (*u.MaxItems < 1 || *u.MaxItems > 500)) {
		writeErr(w, http.StatusBadRequest, "ความถี่ต้องไม่ต่ำกว่า 15 นาที และจำนวนโพสต์ต้องอยู่ระหว่าง 1–500")
		return
	}
	if msg := checkAutoRules(u.AutoMedia, u.AutoMaxAgeDays); msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	wt, err := s.DB.UpdateWatch(r.Context(), id, u)
	if errors.Is(err, db.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "watch not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.withQueued(wt))
}

// checkAutoRules validates the auto-download rules that are set (nil = unchanged).
func checkAutoRules(media *string, maxAgeDays *int) string {
	if media != nil && !slices.Contains([]string{db.AutoMediaAll, db.AutoMediaVideo, db.AutoMediaImage}, *media) {
		return "auto_media ต้องเป็น all, video หรือ image"
	}
	if maxAgeDays != nil && (*maxAgeDays < 0 || *maxAgeDays > db.MaxAutoAgeDays) {
		return "อายุโพสต์ต้องอยู่ระหว่าง 0–3650 วัน (0 = ไม่จำกัด)"
	}
	return ""
}

func (s *Server) deleteWatch(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.DB.DeleteWatch(r.Context(), id); errors.Is(err, db.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "watch not found")
		return
	} else if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) syncWatch(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	wt, err := s.DB.GetWatch(r.Context(), id)
	if errors.Is(err, db.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "watch not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !slices.Contains(s.syncPlatforms(), wt.Platform) {
		writeErr(w, http.StatusConflict, msgSyncOff)
		return
	}
	if s.Syncer != nil && wt.LastStatus != "running" {
		s.Syncer.SyncNow(id)
	}
	writeJSON(w, http.StatusAccepted, s.withQueued(wt))
}

func (s *Server) listRuns(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	runs, err := s.DB.ListRuns(r.Context(), id, 20)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad id")
		return 0, false
	}
	return id, true
}

func (s *Server) save(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad id")
		return
	}
	sv, queued, err := s.DB.QueueSave(r.Context(), id)
	if errors.Is(err, db.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "item not found")
		return
	}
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

// savedFiles returns the downloaded files of a finished save. Only paths inside
// DownloadDir are returned, so the endpoint cannot be used to read other files.
func (s *Server) savedFiles(r *http.Request) ([]string, int, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return nil, http.StatusBadRequest, errors.New("bad id")
	}
	sv, err := s.DB.GetSave(r.Context(), id)
	if errors.Is(err, db.ErrNotFound) || (err == nil && sv.Status != db.StatusDone) {
		return nil, http.StatusNotFound, errors.New("ยังไม่มีไฟล์ที่ดาวน์โหลดเสร็จ")
	}
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	if !within(s.DownloadDir, sv.FilePath) {
		return nil, http.StatusForbidden, errors.New("ไฟล์อยู่นอกโฟลเดอร์ดาวน์โหลด")
	}
	info, err := os.Stat(sv.FilePath)
	if err != nil {
		return nil, http.StatusNotFound, errors.New("ไม่พบไฟล์ในเครื่อง (อาจถูกย้ายหรือลบ)")
	}
	if !info.IsDir() {
		return []string{sv.FilePath}, 0, nil
	}
	entries, err := os.ReadDir(sv.FilePath)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			files = append(files, filepath.Join(sv.FilePath, e.Name()))
		}
	}
	sort.Strings(files)
	if len(files) == 0 {
		return nil, http.StatusNotFound, errors.New("โฟลเดอร์ว่าง")
	}
	return files, 0, nil
}

func (s *Server) listFiles(w http.ResponseWriter, r *http.Request) {
	files, status, err := s.savedFiles(r)
	if err != nil {
		writeErr(w, status, err.Error())
		return
	}
	type file struct {
		URL  string `json:"url"`
		Name string `json:"name"`
		Kind string `json:"kind"` // video, image or other
	}
	out := make([]file, len(files))
	for i, f := range files {
		out[i] = file{URL: r.URL.Path + "/" + strconv.Itoa(i), Name: filepath.Base(f), Kind: kind(f)}
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": out})
}

func (s *Server) serveFile(w http.ResponseWriter, r *http.Request) {
	files, status, err := s.savedFiles(r)
	if err != nil {
		writeErr(w, status, err.Error())
		return
	}
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 0 || n >= len(files) {
		writeErr(w, http.StatusNotFound, "no such file")
		return
	}
	http.ServeFile(w, r, files[n]) // supports Range, so videos can seek
}

func within(dir, path string) bool {
	if dir == "" || path == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func kind(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp4", ".webm", ".mov", ".m4v", ".mkv":
		return "video"
	case ".jpg", ".jpeg", ".png", ".webp", ".gif", ".heic":
		return "image"
	}
	return "other"
}

// isHashtag reports whether q is one word, with or without a leading #.
func isHashtag(q string) bool {
	tag := strings.TrimPrefix(strings.TrimSpace(q), "#")
	return tag != "" && !strings.ContainsAny(tag, " \t#")
}

// parseDay reads YYYY-MM-DD as local midnight, plus addDays; "" gives the zero time.
func parseDay(v string, addDays int) (time.Time, error) {
	if v == "" {
		return time.Time{}, nil
	}
	t, err := time.ParseInLocation(time.DateOnly, v, time.Local)
	if err != nil {
		return t, err
	}
	return t.AddDate(0, 0, addDays), nil
}
