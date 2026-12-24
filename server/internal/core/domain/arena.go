package domain

// Vec is a fixed-point position or offset in sub-units.
type Vec struct {
	X int32 `json:"x"`
	Y int32 `json:"y"`
}

// Rect is an axis-aligned wall in sub-units.
type Rect struct {
	X int32 `json:"x"`
	Y int32 `json:"y"`
	W int32 `json:"w"`
	H int32 `json:"h"`
}

// Arena is a static map: bounds, walls and per-team spawn points.
type Arena struct {
	ID     string   `json:"id"`
	Width  int32    `json:"width"`
	Height int32    `json:"height"`
	Walls  []Rect   `json:"walls"`
	Spawns [2][]Vec `json:"spawns"`
}

// px converts pixels to sub-units.
func px(v int32) int32 { return v * SubPx }

// DefaultArena returns the point-symmetric starter map "foundry".
// Team A spawns on the left, team B on the right.
func DefaultArena() *Arena {
	const w, h = 2000, 1200
	half := []Rect{
		{X: 900, Y: 500, W: 200, H: 200}, // centre block (self-symmetric)
		{X: 400, Y: 200, W: 60, H: 300},
		{X: 400, Y: 800, W: 300, H: 60},
		{X: 850, Y: 100, W: 300, H: 40},
		{X: 200, Y: 560, W: 120, H: 80},
		{X: 650, Y: 420, W: 40, H: 160},
	}
	a := &Arena{ID: "foundry", Width: px(w), Height: px(h)}
	for i, r := range half {
		a.Walls = append(a.Walls, Rect{X: px(r.X), Y: px(r.Y), W: px(r.W), H: px(r.H)})
		if i == 0 {
			continue
		}
		m := Rect{X: w - r.X - r.W, Y: h - r.Y - r.H, W: r.W, H: r.H}
		a.Walls = append(a.Walls, Rect{X: px(m.X), Y: px(m.Y), W: px(m.W), H: px(m.H)})
	}
	for _, y := range []int32{200, 400, 600, 800, 1000} {
		a.Spawns[TeamA] = append(a.Spawns[TeamA], Vec{X: px(90), Y: px(y)})
		a.Spawns[TeamB] = append(a.Spawns[TeamB], Vec{X: px(w - 90), Y: px(h - y)})
	}
	return a
}

// OpenArena is a wall-free practice map, also used by tests. Team A spawns
// on the left, team B 600 px to the right on the same line.
func OpenArena() *Arena {
	return &Arena{
		ID: "open", Width: px(2000), Height: px(1200),
		Spawns: [2][]Vec{{{X: px(100), Y: px(600)}}, {{X: px(700), Y: px(600)}}},
	}
}
