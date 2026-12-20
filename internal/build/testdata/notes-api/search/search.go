package search

import (
	"encoding/json"
	"net/http"
	"strings"

	notes "app/internal/features/notes"
)

// Feature finds notes by their text.
type Feature struct{ deps Deps }

func New(deps Deps) (*Feature, error) { return &Feature{deps: deps}, nil }

func (f *Feature) Routes(mux *http.ServeMux) { mux.HandleFunc("GET /search", f.search) }

func (f *Feature) search(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	query := strings.ToLower(r.URL.Query().Get("q"))
	if query == "" {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "say what to search for with ?q="})
		return
	}
	found := []notes.Note{}
	for _, note := range f.deps.Notes.All() {
		if strings.Contains(strings.ToLower(note.Text), query) {
			found = append(found, note)
		}
	}
	json.NewEncoder(w).Encode(found)
}
