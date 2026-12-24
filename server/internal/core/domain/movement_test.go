package domain

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"
)

var update = flag.Bool("update", false, "rewrite golden files in testdata")

func TestMoveStraightAndDiagonal(t *testing.T) {
	a := &Arena{Width: px(1000), Height: px(1000)}
	start := Vec{X: px(500), Y: px(500)}
	if got := a.Move(start, BtnRight); got != (Vec{X: start.X + MoveSpeed, Y: start.Y}) {
		t.Fatalf("right: got %+v", got)
	}
	got := a.Move(start, BtnUp|BtnLeft)
	if got != (Vec{X: start.X - DiagSpeed, Y: start.Y - DiagSpeed}) {
		t.Fatalf("diag: got %+v", got)
	}
	if got := a.Move(start, BtnUp|BtnDown); got != start {
		t.Fatalf("opposing buttons should cancel, got %+v", got)
	}
}

func TestMoveClampsToBounds(t *testing.T) {
	a := &Arena{Width: px(1000), Height: px(1000)}
	p := Vec{X: PlayerRadius + 3, Y: px(500)}
	if got := a.Move(p, BtnLeft); got.X != PlayerRadius {
		t.Fatalf("want clamp to radius, got %d", got.X)
	}
}

func TestMoveSlidesFlushAgainstWall(t *testing.T) {
	wall := Rect{X: px(600), Y: px(0), W: px(50), H: px(1000)}
	a := &Arena{Width: px(1000), Height: px(1000), Walls: []Rect{wall}}
	p := Vec{X: px(500), Y: px(500)}
	for i := 0; i < 100; i++ {
		p = a.Move(p, BtnRight)
	}
	want := wall.X - PlayerRadius
	if p.X != want {
		t.Fatalf("want flush at %d, got %d", want, p.X)
	}
	if a.Blocked(p.X, p.Y) {
		t.Fatal("ended inside wall")
	}
	// Sliding along the wall still works.
	q := a.Move(p, BtnRight|BtnDown)
	if q.Y <= p.Y {
		t.Fatalf("expected to slide down, got %+v", q)
	}
}

func TestDefaultArenaSpawnsAreClear(t *testing.T) {
	a := DefaultArena()
	for team, sp := range a.Spawns {
		for _, s := range sp {
			if a.Blocked(s.X, s.Y) {
				t.Fatalf("team %d spawn %+v inside wall", team, s)
			}
		}
	}
}

// movementGolden is shared with the TypeScript client tests
// (client/src/sim.test.ts) to prove both implementations agree bit for bit.
type movementGolden struct {
	Arena *Arena         `json:"arena"`
	Cases []movementCase `json:"cases"`
}

type movementCase struct {
	Start   Vec   `json:"start"`
	Buttons []int `json:"buttons"` // []int, not []uint8, so JSON is an array not base64
	Want    []Vec `json:"want"`
}

func buildMovementGolden() movementGolden {
	a := DefaultArena()
	rng := NewRNG(42)
	g := movementGolden{Arena: a}
	for c := 0; c < 12; c++ {
		team := c % 2
		start := a.Spawns[team][c%len(a.Spawns[team])]
		mc := movementCase{Start: start}
		p := start
		var held uint8
		for i := 0; i < 600; i++ {
			if i%20 == 0 {
				held = uint8(rng.Intn(16))
			}
			p = a.Move(p, held)
			mc.Buttons = append(mc.Buttons, int(held))
			mc.Want = append(mc.Want, p)
		}
		g.Cases = append(g.Cases, mc)
	}
	return g
}

func TestMovementGolden(t *testing.T) {
	path := filepath.Join("testdata", "movement_golden.json")
	g := buildMovementGolden()
	if *update {
		b, err := json.Marshal(g)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden (run with -update to create): %v", err)
	}
	var stored movementGolden
	if err := json.Unmarshal(b, &stored); err != nil {
		t.Fatal(err)
	}
	for ci, c := range stored.Cases {
		for i, w := range c.Want {
			if g.Cases[ci].Want[i] != w {
				t.Fatalf("case %d step %d: got %+v want %+v", ci, i, g.Cases[ci].Want[i], w)
			}
		}
	}
}
