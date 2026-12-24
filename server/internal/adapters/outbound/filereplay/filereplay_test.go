package filereplay

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
)

func TestSaveLoad(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &domain.Replay{Version: 1, MatchID: "m-1", ArenaID: "open", Seed: 5, FinalHash: 99,
		Ticks: []domain.TickInputs{{Tick: 1, Inputs: []domain.PlayerInputs{{ID: 1, Inputs: []domain.Input{{Seq: 1, Buttons: 3}}}}}}}
	id, err := s.Save(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Load(context.Background(), id)
	if err != nil || got.FinalHash != 99 || got.Ticks[0].Inputs[0].Inputs[0].Buttons != 3 {
		t.Fatalf("got %+v err %v", got, err)
	}
	if _, err := s.Load(context.Background(), "../etc/passwd"); err == nil {
		t.Fatal("path traversal accepted")
	}
}

func TestListNewestFirstWithLimit(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now().Add(-time.Hour)
	for i, id := range []string{"m-b", "m-a", "m-c"} {
		if _, err := s.Save(context.Background(), &domain.Replay{MatchID: id}); err != nil {
			t.Fatal(err)
		}
		mod := base.Add(time.Duration(i) * time.Minute)
		if err := os.Chtimes(filepath.Join(dir, id+".replay.json"), mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.List(context.Background(), 2)
	if err != nil || len(got) != 2 || got[0] != "m-c" || got[1] != "m-a" {
		t.Fatalf("list %v %v", got, err)
	}
}
