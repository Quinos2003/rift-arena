// Package filereplay stores replays as JSON files in a directory.
package filereplay

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
)

var safeID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Store writes <dir>/<matchID>.replay.json.
type Store struct{ dir string }

var _ ports.ReplayStore = (*Store)(nil)

// New creates the directory if needed.
func New(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return &Store{dir: dir}, nil
}

func (s *Store) path(id string) (string, error) {
	if !safeID.MatchString(id) {
		return "", fmt.Errorf("filereplay: invalid id %q", id)
	}
	return filepath.Join(s.dir, id+".replay.json"), nil
}

func (s *Store) Save(_ context.Context, r *domain.Replay) (string, error) {
	p, err := s.path(r.MatchID)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return "", err
	}
	return r.MatchID, os.Rename(tmp, p)
}

func (s *Store) Load(_ context.Context, id string) (*domain.Replay, error) {
	p, err := s.path(id)
	if err != nil {
		return nil, err
	}
	return LoadFile(p)
}

// List returns the ids of stored replays.
func (s *Store) List() ([]string, error) {
	matches, err := filepath.Glob(filepath.Join(s.dir, "*.replay.json"))
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(matches))
	for _, m := range matches {
		ids = append(ids, strings.TrimSuffix(filepath.Base(m), ".replay.json"))
	}
	return ids, nil
}

// LoadFile reads a replay from an explicit path.
func LoadFile(path string) (*domain.Replay, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var r domain.Replay
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	return &r, nil
}
