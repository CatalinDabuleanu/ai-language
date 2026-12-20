package notes

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

// Note is a short text.
type Note struct {
	ID   int    `json:"id"`
	Text string `json:"text"`
}

// Feature stores notes in memory.
type Feature struct {
	mu    sync.RWMutex
	notes []Note
}

func New(deps Deps) (*Feature, error) { return &Feature{notes: []Note{}}, nil }

func (f *Feature) Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /notes", f.create)
	mux.HandleFunc("GET /notes", f.list)
	mux.HandleFunc("GET /notes/{id}", f.read)
}

// All returns every note, oldest first.
func (f *Feature) All() []Note {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return append([]Note{}, f.notes...)
}

func (f *Feature) create(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&input); err != nil {
		answer(w, http.StatusBadRequest, map[string]string{"error": "the body must be JSON with a text"})
		return
	}
	if strings.TrimSpace(input.Text) == "" || utf8.RuneCountInString(input.Text) > 1000 {
		answer(w, http.StatusBadRequest, map[string]string{"error": "text must have 1 to 1000 characters"})
		return
	}
	f.mu.Lock()
	note := Note{ID: len(f.notes) + 1, Text: input.Text}
	f.notes = append(f.notes, note)
	f.mu.Unlock()
	answer(w, http.StatusCreated, note)
}

func (f *Feature) list(w http.ResponseWriter, r *http.Request) { answer(w, http.StatusOK, f.All()) }

func (f *Feature) read(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	notes := f.All()
	if err != nil || id < 1 || id > len(notes) {
		answer(w, http.StatusNotFound, map[string]string{"error": "there is no such note"})
		return
	}
	answer(w, http.StatusOK, notes[id-1])
}

func answer(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}
