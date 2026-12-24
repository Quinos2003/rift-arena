// Package replayhttp serves the replay viewer's HTTP API:
//
//	GET /api/replays       newest playable matches, JSON
//	GET /api/replays/{id}  replay stream (wire.ReplayMagic format), gzip if accepted
package replayhttp

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"

	"github.com/Quinos2003/rift-arena/server/internal/core/service/replayview"
)

// Viewer is the slice of replayview.Viewer the handlers use.
type Viewer interface {
	List(ctx context.Context) ([]replayview.Summary, error)
	Stream(ctx context.Context, id string) ([]byte, error)
}

var validID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Register adds the routes to mux.
func Register(mux *http.ServeMux, v Viewer, log *slog.Logger) {
	mux.HandleFunc("GET /api/replays", func(w http.ResponseWriter, r *http.Request) {
		list, err := v.List(r.Context())
		if err != nil {
			log.Error("replay list", "err", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(list)
	})
	mux.HandleFunc("GET /api/replays/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !validID.MatchString(id) {
			http.Error(w, "bad replay id", http.StatusBadRequest)
			return
		}
		b, err := v.Stream(r.Context(), id)
		switch {
		case errors.Is(err, replayview.ErrBusy):
			w.Header().Set("Retry-After", "2")
			http.Error(w, "busy, retry shortly", http.StatusServiceUnavailable)
			return
		case err != nil:
			http.Error(w, "replay unavailable", http.StatusNotFound)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Cache-Control", "public, max-age=86400, immutable") // replays never change
		h.Set("Vary", "Accept-Encoding")
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			_, _ = w.Write(b)
			return
		}
		h.Set("Content-Encoding", "gzip")
		gz := gzip.NewWriter(w)
		_, _ = gz.Write(b)
		_ = gz.Close()
	})
}
