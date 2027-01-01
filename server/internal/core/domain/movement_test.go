package domain

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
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
	// The TS test feeds Start and Buttons from this file, so the whole file
	// must equal what the generator produces, not just Want.
	if !reflect.DeepEqual(stored.Arena, g.Arena) {
		t.Fatal("stored arena differs from DefaultArena; rerun with -update and update the client")
	}
	if len(stored.Cases) != len(g.Cases) {
		t.Fatalf("stored %d cases, generator %d", len(stored.Cases), len(g.Cases))
	}
	for ci, c := range stored.Cases {
		gc := g.Cases[ci]
		if c.Start != gc.Start || !reflect.DeepEqual(c.Buttons, gc.Buttons) || len(c.Want) != len(gc.Want) {
			t.Fatalf("case %d: stored start or buttons differ from the generator", ci)
		}
		for i, w := range c.Want {
			if gc.Want[i] != w {
				t.Fatalf("case %d step %d: got %+v want %+v", ci, i, gc.Want[i], w)
			}
		}
	}
}

// The default map is point-symmetric: every wall and spawn has its mirror
// through the centre, so neither team has a better side.
func TestDefaultArenaIsPointSymmetric(t *testing.T) {
	a := DefaultArena()
	mirror := func(r Rect) Rect { return Rect{X: a.Width - r.X - r.W, Y: a.Height - r.Y - r.H, W: r.W, H: r.H} }
	for _, w := range a.Walls {
		found := false
		for _, o := range a.Walls {
			found = found || o == mirror(w)
		}
		if !found {
			t.Errorf("wall %+v has no mirror", w)
		}
	}
	if len(a.Spawns[TeamA]) != len(a.Spawns[TeamB]) {
		t.Fatal("teams have different spawn counts")
	}
	for i, s := range a.Spawns[TeamA] {
		if m := (Vec{a.Width - s.X, a.Height - s.Y}); a.Spawns[TeamB][i] != m {
			t.Errorf("spawn %d: team B %+v, mirror of team A %+v", i, a.Spawns[TeamB][i], m)
		}
	}
}

// Every spawn can reach every other: a BFS over player-centre positions on
// a 10 px lattice (all spawns lie on it) from team A's first spawn.
func TestDefaultArenaSpawnsAreConnected(t *testing.T) {
	a := DefaultArena()
	const step = 10 * SubPx
	cols, rows := int(a.Width/step)+1, int(a.Height/step)+1
	free := func(c, r int) bool {
		x, y := int32(c)*step, int32(r)*step
		return x >= PlayerRadius && y >= PlayerRadius && x <= a.Width-PlayerRadius && y <= a.Height-PlayerRadius && !a.Blocked(x, y)
	}
	seen := make([]bool, cols*rows)
	start := a.Spawns[TeamA][0]
	queue := []int{int(start.Y/step)*cols + int(start.X/step)}
	seen[queue[0]] = true
	for len(queue) > 0 {
		i := queue[0]
		queue = queue[1:]
		c, r := i%cols, i/cols
		for _, d := range [][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
			nc, nr := c+d[0], r+d[1]
			if nc < 0 || nr < 0 || nc >= cols || nr >= rows || seen[nr*cols+nc] || !free(nc, nr) {
				continue
			}
			seen[nr*cols+nc] = true
			queue = append(queue, nr*cols+nc)
		}
	}
	for team, sp := range a.Spawns {
		for _, s := range sp {
			if s.X%step != 0 || s.Y%step != 0 || !seen[int(s.Y/step)*cols+int(s.X/step)] {
				t.Errorf("team %d spawn %+v not reachable from team A's first spawn", team, s)
			}
		}
	}
}
