package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/taoskydrunk/4pmsave/internal/db"
)

func (s *Server) listLabels(w http.ResponseWriter, r *http.Request) {
	ls, err := s.DB.ListLabels(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"labels": ls})
}

func readName(w http.ResponseWriter, r *http.Request) (string, bool) {
	var in struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON")
		return "", false
	}
	return in.Name, true
}

func labelErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, db.ErrBadLabel):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, db.ErrDuplicate):
		writeErr(w, http.StatusConflict, "มีป้ายชื่อนี้อยู่แล้ว")
	case errors.Is(err, db.ErrNotFound):
		writeErr(w, http.StatusNotFound, "ไม่พบป้ายหรือโพสต์")
	default:
		writeErr(w, http.StatusInternalServerError, err.Error())
	}
}

func (s *Server) createLabel(w http.ResponseWriter, r *http.Request) {
	name, ok := readName(w, r)
	if !ok {
		return
	}
	l, err := s.DB.EnsureLabel(r.Context(), name)
	if err != nil {
		labelErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, l)
}

func (s *Server) renameLabel(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	name, ok := readName(w, r)
	if !ok {
		return
	}
	l, err := s.DB.RenameLabel(r.Context(), id, name)
	if err != nil {
		labelErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, l)
}

func (s *Server) deleteLabel(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.DB.DeleteLabel(r.Context(), id); err != nil {
		labelErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// addItemLabel tags an item with a label by name, creating the label if new.
func (s *Server) addItemLabel(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	name, ok := readName(w, r)
	if !ok {
		return
	}
	if _, err := s.DB.GetItem(r.Context(), id); err != nil {
		labelErr(w, err)
		return
	}
	l, err := s.DB.EnsureLabel(r.Context(), name)
	if err == nil {
		err = s.DB.AddItemLabel(r.Context(), id, l.ID)
	}
	if err != nil {
		labelErr(w, err)
		return
	}
	s.writeItem(w, r, id)
}

func (s *Server) removeItemLabel(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	labelID, err := strconv.ParseInt(r.PathValue("label"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad label")
		return
	}
	if err := s.DB.RemoveItemLabel(r.Context(), id, labelID); err != nil {
		labelErr(w, err)
		return
	}
	s.writeItem(w, r, id)
}

func (s *Server) writeItem(w http.ResponseWriter, r *http.Request, id int64) {
	it, err := s.DB.GetItem(r.Context(), id)
	if err != nil {
		labelErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, it)
}

// authors suggests poster names for the author filter.
func (s *Server) authors(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	as, err := s.DB.Authors(r.Context(), q.Get("platform"), q.Get("saved") == "1", 500)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"authors": as})
}
