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

func TestArenasAreValid(t *testing.T) {
	for _, id := range append(RankedArenas(), "open") {
		a := ArenaByID(id)
		if a == nil || a.ID != id {
			t.Fatalf("arena %q not registered", id)
		}
		for team, sp := range a.Spawns {
			if len(sp) == 0 {
				t.Fatalf("%s: team %d has no spawns", id, team)
			}
			for _, s := range sp {
				if a.Blocked(s.X, s.Y) {
					t.Fatalf("%s: team %d spawn %+v inside wall", id, team, s)
				}
			}
		}
		for _, w := range a.Walls {
			if w.W <= 0 || w.H <= 0 || w.X < 0 || w.Y < 0 || w.X+w.W > a.Width || w.Y+w.H > a.Height {
				t.Fatalf("%s: wall %+v out of bounds", id, w)
			}
			// Point symmetry: every wall has its rotated twin.
			twin := Rect{X: a.Width - w.X - w.W, Y: a.Height - w.Y - w.H, W: w.W, H: w.H}
			found := false
			for _, o := range a.Walls {
				found = found || o == twin
			}
			if !found {
				t.Fatalf("%s: wall %+v has no symmetric twin", id, w)
			}
		}
		if reachable(a) < 0.6 {
			t.Fatalf("%s: only %.0f%% of the floor is reachable from spawn", id, 100*reachable(a))
		}
	}
}

// reachable flood-fills a 20 px grid from team A's first spawn using the
// real collision test and returns the reachable fraction of free cells. It
// also requires team B's spawns to be reachable, so no map seals a side.
func reachable(a *Arena) float64 {
	const step = 20 * SubPx
	cols, rows := int(a.Width/step), int(a.Height/step)
	free := func(c, r int) bool {
		x, y := int32(c)*step+step/2, int32(r)*step+step/2
		return x >= PlayerRadius && y >= PlayerRadius && x <= a.Width-PlayerRadius && y <= a.Height-PlayerRadius && !a.Blocked(x, y)
	}
	seen := make([]bool, cols*rows)
	start := a.Spawns[TeamA][0]
	queue := [][2]int{{int(start.X / step), int(start.Y / step)}}
	seen[queue[0][1]*cols+queue[0][0]] = true
	n := 0
	for len(queue) > 0 {
		c := queue[0]
		queue = queue[1:]
		n++
		for _, d := range [][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
			x, y := c[0]+d[0], c[1]+d[1]
			if x >= 0 && y >= 0 && x < cols && y < rows && !seen[y*cols+x] && free(x, y) {
				seen[y*cols+x] = true
				queue = append(queue, [2]int{x, y})
			}
		}
	}
	for _, s := range a.Spawns[TeamB] {
		if !seen[int(s.Y/step)*cols+int(s.X/step)] {
			return 0
		}
	}
	total := 0
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			if free(c, r) {
				total++
			}
		}
	}
	return float64(n) / float64(total)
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
