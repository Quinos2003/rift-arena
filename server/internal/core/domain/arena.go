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

// symmetricArena builds a point-symmetric map: every wall in half is also
// placed rotated 180 degrees about the centre; selfSym walls are placed
// once (they must already be symmetric). Team A spawns on the left.
func symmetricArena(id string, selfSym, half []Rect) *Arena {
	const w, h = 2000, 1200
	a := &Arena{ID: id, Width: px(w), Height: px(h)}
	add := func(r Rect) { a.Walls = append(a.Walls, Rect{X: px(r.X), Y: px(r.Y), W: px(r.W), H: px(r.H)}) }
	for _, r := range selfSym {
		add(r)
	}
	for _, r := range half {
		add(r)
		add(Rect{X: w - r.X - r.W, Y: h - r.Y - r.H, W: r.W, H: r.H})
	}
	for _, y := range []int32{200, 400, 600, 800, 1000} {
		a.Spawns[TeamA] = append(a.Spawns[TeamA], Vec{X: px(90), Y: px(y)})
		a.Spawns[TeamB] = append(a.Spawns[TeamB], Vec{X: px(w - 90), Y: px(h - y)})
	}
	return a
}

// DefaultArena returns the starter map "foundry": a central block with
// scattered cover.
func DefaultArena() *Arena {
	return symmetricArena("foundry",
		[]Rect{{X: 900, Y: 500, W: 200, H: 200}},
		[]Rect{
			{X: 400, Y: 200, W: 60, H: 300},
			{X: 400, Y: 800, W: 300, H: 60},
			{X: 850, Y: 100, W: 300, H: 40},
			{X: 200, Y: 560, W: 120, H: 80},
			{X: 650, Y: 420, W: 40, H: 160},
		})
}

// CanyonArena is "canyon": a tall central spine with long side lanes that
// favour the long-range lance.
func CanyonArena() *Arena {
	return symmetricArena("canyon",
		[]Rect{{X: 970, Y: 300, W: 60, H: 600}},
		[]Rect{
			{X: 220, Y: 320, W: 40, H: 200},
			{X: 500, Y: 150, W: 300, H: 40},
			{X: 520, Y: 560, W: 200, H: 80},
			{X: 780, Y: 330, W: 40, H: 180},
			{X: 300, Y: 860, W: 260, H: 40},
		})
}

// TwinGatesArena is "twin-gates": a dividing wall with two narrow gates and
// tight cover that favours the scattergun.
func TwinGatesArena() *Arena {
	return symmetricArena("twin-gates",
		[]Rect{{X: 960, Y: 520, W: 80, H: 160}},
		[]Rect{
			{X: 960, Y: 0, W: 80, H: 400},
			{X: 380, Y: 280, W: 80, H: 80},
			{X: 640, Y: 180, W: 60, H: 280},
			{X: 240, Y: 640, W: 180, H: 40},
			{X: 640, Y: 780, W: 160, H: 60},
		})
}

// RankedArenas is the map rotation for matchmade games.
func RankedArenas() []string { return []string{"foundry", "canyon", "twin-gates"} }

// OpenArena is a wall-free practice map, also used by tests. Team A spawns
// on the left, team B 600 px to the right on the same line.
func OpenArena() *Arena {
	return &Arena{
		ID: "open", Width: px(2000), Height: px(1200),
		Spawns: [2][]Vec{{{X: px(100), Y: px(600)}}, {{X: px(700), Y: px(600)}}},
	}
}
