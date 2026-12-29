package render_test

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"testing"

	"eucli-factorio-agent/internal/render"
)

func sampleScene() render.VisualScene {
	return render.VisualScene{
		Surface:      "nauvis",
		Force:        "player",
		AsOfTick:     1234,
		WorldRev:     9,
		Center:       render.Point{X: 0, Y: 0},
		Origin:       render.TileCoord{X: -6, Y: -4},
		Width:        12,
		Height:       8,
		ChartedTiles: 80,
		FogTiles:     16,
		Tiles: render.LuaSlice[string]{
			"........??..",
			".~~.....??..",
			".~~..RR.??..",
			".....RR.??..",
			"..T.....??..",
			"........??..",
			"........??..",
			"........??..",
		},
		Entities: render.LuaSlice[render.SceneEntity]{
			{
				Name:      "assembling-machine-2",
				Type:      "assembling-machine",
				Category:  "machine",
				Position:  render.Point{X: -2.5, Y: -1.5},
				Box:       render.SceneBox{X1: -4, Y1: -3, X2: -1, Y2: 0},
				Direction: 4,
				Force:     "player",
				Status:    "no_power",
				Recipe:    "iron-gear-wheel",
			},
			{
				Name:      "transport-belt",
				Type:      "transport-belt",
				Category:  "belt",
				Position:  render.Point{X: -0.5, Y: -1.5},
				Box:       render.SceneBox{X1: -1, Y1: -2, X2: 0, Y2: -1},
				Direction: 4,
				Force:     "player",
			},
			{
				Name:      "inserter",
				Type:      "inserter",
				Category:  "inserter",
				Position:  render.Point{X: -0.5, Y: -0.5},
				Box:       render.SceneBox{X1: -1, Y1: -1, X2: 0, Y2: 0},
				Direction: 0,
				Force:     "player",
			},
			{
				Name:      "entity-ghost",
				Type:      "entity-ghost",
				Category:  "ghost",
				GhostName: "stone-furnace",
				Position:  render.Point{X: 1, Y: 1},
				Box:       render.SceneBox{X1: 0, Y1: 0, X2: 2, Y2: 2},
				Direction: 8,
				Force:     "player",
			},
		},
		ReservedSlots: render.LuaSlice[render.SceneSlot]{
			{X: -1, Y: 0, Kind: "pickup"},
			{X: -1, Y: -2, Kind: "drop"},
		},
		Actors: render.LuaSlice[render.SceneActor]{
			{ActorID: "alpha", Position: render.Point{X: -4.5, Y: 1.5}, UnitNumber: 101},
			{ActorID: "beta", Position: render.Point{X: 0.5, Y: 2.5}, UnitNumber: 102},
		},
	}
}

func decodePNG(t *testing.T, raw []byte) image.Image {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("png.Decode failed: %v", err)
	}
	return img
}

func countDiffPixels(a, b image.Image) int {
	ba, bb := a.Bounds(), b.Bounds()
	if ba != bb {
		return -1
	}
	diffs := 0
	for y := ba.Min.Y; y < ba.Max.Y; y++ {
		for x := ba.Min.X; x < ba.Max.X; x++ {
			r1, g1, b1, a1 := a.At(x, y).RGBA()
			r2, g2, b2, a2 := b.At(x, y).RGBA()
			if r1 != r2 || g1 != g2 || b1 != b2 || a1 != a2 {
				diffs++
			}
		}
	}
	return diffs
}

func TestRenderDefaultsGridCoordsLegendAndDeterminism(t *testing.T) {
	scene := sampleScene()

	// Default options must enable grid, coords, and legend with 24px tiles.
	resolved := render.ResolveOptions(render.Options{})
	if !resolved.ShowGrid || !resolved.ShowCoords || !resolved.ShowLegend || resolved.TilePixels != render.DefaultTilePixels {
		t.Fatalf("unexpected default resolved options: %+v", resolved)
	}

	raw1, w1, h1, err := render.RenderSchematicPNG(scene, render.Options{})
	if err != nil {
		t.Fatalf("RenderSchematicPNG default failed: %v", err)
	}
	img1 := decodePNG(t, raw1)
	if img1.Bounds().Dx() != w1 || img1.Bounds().Dy() != h1 {
		t.Fatalf("returned dims (%dx%d) mismatch decoded PNG (%dx%d)", w1, h1, img1.Bounds().Dx(), img1.Bounds().Dy())
	}

	// Byte-for-byte determinism.
	raw2, w2, h2, err := render.RenderSchematicPNG(scene, render.Options{})
	if err != nil {
		t.Fatalf("second RenderSchematicPNG failed: %v", err)
	}
	if w1 != w2 || h1 != h2 || !bytes.Equal(raw1, raw2) {
		t.Fatalf("expected byte-for-byte deterministic PNG output")
	}

	// Toggling ShowGrid=false keeps exact image dimensions but visibly alters pixels.
	noGridRaw, ngW, ngH, err := render.RenderSchematicPNG(scene, render.Options{
		ShowGrid: render.BoolPtr(false),
	})
	if err != nil {
		t.Fatalf("RenderSchematicPNG ShowGrid=false failed: %v", err)
	}
	if ngW != w1 || ngH != h1 {
		t.Fatalf("ShowGrid toggle should keep dimensions (%dx%d vs %dx%d)", ngW, ngH, w1, h1)
	}
	noGridImg := decodePNG(t, noGridRaw)
	if diff := countDiffPixels(img1, noGridImg); diff <= 50 {
		t.Fatalf("expected ShowGrid=false to visibly differ from grid=true, diff=%d", diff)
	}

	// Toggling ShowCoords=false shrinks ruler margins cleanly.
	noCoordsRaw, ncW, ncH, err := render.RenderSchematicPNG(scene, render.Options{
		ShowCoords: render.BoolPtr(false),
	})
	if err != nil {
		t.Fatalf("RenderSchematicPNG ShowCoords=false failed: %v", err)
	}
	_ = decodePNG(t, noCoordsRaw)
	if ncW >= w1 || ncH >= h1 {
		t.Fatalf("expected ShowCoords=false (%dx%d) to be smaller than ShowCoords=true (%dx%d)", ncW, ncH, w1, h1)
	}

	// Toggling ShowLegend=false reduces image height cleanly.
	noLegRaw, nlW, nlH, err := render.RenderSchematicPNG(scene, render.Options{
		ShowLegend: render.BoolPtr(false),
	})
	if err != nil {
		t.Fatalf("RenderSchematicPNG ShowLegend=false failed: %v", err)
	}
	_ = decodePNG(t, noLegRaw)
	if nlW != w1 || nlH >= h1 {
		t.Fatalf("expected ShowLegend=false (%dx%d) to keep width and reduce height vs (%dx%d)", nlW, nlH, w1, h1)
	}
}

func TestRenderFogEntitiesGhostsActorsAndValidation(t *testing.T) {
	base := render.VisualScene{
		Surface: "nauvis",
		Origin:  render.TileCoord{X: 0, Y: 0},
		Width:   10,
		Height:  10,
		Tiles: render.LuaSlice[string]{
			"..........", "..........", "..........", "..........", "..........",
			"..........", "..........", "..........", "..........", "..........",
		},
	}
	emptyRaw, _, _, err := render.RenderSchematicPNG(base, render.Options{TilePixels: 20})
	if err != nil {
		t.Fatalf("render empty ground failed: %v", err)
	}
	emptyImg := decodePNG(t, emptyRaw)

	// Add fog + water + entity + ghost + actor -> must produce substantial visual differences.
	rich := base
	rich.FogTiles = 20
	rich.Tiles = render.LuaSlice[string]{
		"~~~~....??", "~~~~....??", "........??", "........??", "........??",
		"........??", "........??", "........??", "........??", "........??",
	}
	rich.Entities = render.LuaSlice[render.SceneEntity]{
		{
			Name: "stone-furnace", Type: "furnace", Category: "machine",
			Position: render.Point{X: 4, Y: 4}, Box: render.SceneBox{X1: 3, Y1: 3, X2: 5, Y2: 5},
			Direction: 0, Status: "no_fuel",
		},
		{
			Name: "entity-ghost", Type: "entity-ghost", Category: "ghost", GhostName: "transport-belt",
			Position: render.Point{X: 6.5, Y: 4.5}, Box: render.SceneBox{X1: 6, Y1: 4, X2: 7, Y2: 5},
			Direction: 4,
		},
	}
	rich.Actors = render.LuaSlice[render.SceneActor]{
		{ActorID: "alpha", Position: render.Point{X: 2.5, Y: 7.5}, UnitNumber: 1},
	}
	richRaw, _, _, err := render.RenderSchematicPNG(rich, render.Options{TilePixels: 20})
	if err != nil {
		t.Fatalf("render rich scene failed: %v", err)
	}
	richImg := decodePNG(t, richRaw)
	if diff := countDiffPixels(emptyImg, richImg); diff < 500 {
		t.Fatalf("expected rich scene to visibly render terrain/fog/entities/ghosts/actors, diff=%d", diff)
	}

	// Invalid dimensions fail fast.
	if _, _, _, err := render.RenderSchematicPNG(render.VisualScene{Width: 0, Height: 10}, render.Options{}); err == nil {
		t.Fatal("expected error for zero width scene")
	}
	if _, _, _, err := render.RenderSchematicPNG(render.VisualScene{Width: 65, Height: 10}, render.Options{}); err == nil {
		t.Fatal("expected error for >64 width scene")
	}
}

func TestVisualSceneUnmarshalEmptyLuaTables(t *testing.T) {
	// Factorio 2.1 helpers.table_to_json encodes empty Lua arrays as `{}`.
	raw := `{
		"surface": "nauvis",
		"force": "player",
		"as_of_tick": 42,
		"center": {"x": 0, "y": 0},
		"origin": {"x": -4, "y": -4},
		"width": 8,
		"height": 8,
		"charted_tiles": 64,
		"fog_tiles": 0,
		"tiles": ["........","........","........","........","........","........","........","........"],
		"entities": {},
		"reserved_slots": {},
		"actors": {}
	}`
	var scene render.VisualScene
	if err := json.Unmarshal([]byte(raw), &scene); err != nil {
		t.Fatalf("unmarshal VisualScene with empty Lua tables failed: %v", err)
	}
	if len(scene.Entities) != 0 || len(scene.ReservedSlots) != 0 || len(scene.Actors) != 0 || len(scene.Tiles) != 8 {
		t.Fatalf("unexpected decoded scene counts: tiles=%d ents=%d slots=%d actors=%d",
			len(scene.Tiles), len(scene.Entities), len(scene.ReservedSlots), len(scene.Actors))
	}
}

func TestRenderActorDisplayNameASCIIAndChineseFallback(t *testing.T) {
	// Verify JSON unmarshaling of optional display_name and label fields on SceneActor.
	raw := `{
		"surface": "nauvis",
		"force": "player",
		"as_of_tick": 99,
		"center": {"x": 5, "y": 5},
		"origin": {"x": 0, "y": 0},
		"width": 10,
		"height": 10,
		"charted_tiles": 100,
		"fog_tiles": 0,
		"tiles": [
			"..........", "..........", "..........", "..........", "..........",
			"..........", "..........", "..........", "..........", ".........."
		],
		"entities": {},
		"reserved_slots": {},
		"actors": [
			{"actor_id": "a1", "display_name": "Smith-01", "label": "[AI] Smith-01", "position": {"x": 5, "y": 5}, "unit_number": 7}
		]
	}`
	var decoded render.VisualScene
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("unmarshal VisualScene with actor display_name failed: %v", err)
	}
	if len(decoded.Actors) != 1 || decoded.Actors[0].DisplayName != "Smith-01" || decoded.Actors[0].Label != "[AI] Smith-01" {
		t.Fatalf("unexpected decoded actor profile fields: %+v", decoded.Actors)
	}

	makeScene := func(actor render.SceneActor) render.VisualScene {
		return render.VisualScene{
			Surface: "nauvis",
			Force:   "player",
			Origin:  render.TileCoord{X: 0, Y: 0},
			Width:   10,
			Height:  10,
			Tiles: render.LuaSlice[string]{
				"..........", "..........", "..........", "..........", "..........",
				"..........", "..........", "..........", "..........", "..........",
			},
			Actors: render.LuaSlice[render.SceneActor]{actor},
		}
	}

	pos := render.Point{X: 5, Y: 5}
	rawFallbackID, _, _, err := render.RenderSchematicPNG(makeScene(render.SceneActor{
		ActorID: "a1", Position: pos, UnitNumber: 7,
	}), render.Options{TilePixels: 24})
	if err != nil {
		t.Fatalf("render baseline actor_id failed: %v", err)
	}
	rawASCIIExpected, _, _, err := render.RenderSchematicPNG(makeScene(render.SceneActor{
		ActorID: "Smith-01", Position: pos, UnitNumber: 7,
	}), render.Options{TilePixels: 24})
	if err != nil {
		t.Fatalf("render expected ASCII label failed: %v", err)
	}
	rawASCIIDisplay, _, _, err := render.RenderSchematicPNG(makeScene(render.SceneActor{
		ActorID: "a1", DisplayName: "Smith-01", Label: "[AI] Smith-01", Position: pos, UnitNumber: 7,
	}), render.Options{TilePixels: 24})
	if err != nil {
		t.Fatalf("render ASCII display_name failed: %v", err)
	}
	if !bytes.Equal(rawASCIIDisplay, rawASCIIExpected) {
		t.Fatal("printable ASCII DisplayName must be rendered instead of ActorID")
	}
	if bytes.Equal(rawASCIIDisplay, rawFallbackID) {
		t.Fatal("ASCII DisplayName 'Smith-01' should render visibly differently from ActorID 'a1'")
	}

	// Non-ASCII (Chinese) DisplayName must safely fall back to ActorID so 5x7 ASCII font never draws garbled '?' glyphs.
	rawChineseDisplay, _, _, err := render.RenderSchematicPNG(makeScene(render.SceneActor{
		ActorID: "a1", DisplayName: "铁匠晶晶", Label: "[AI] 铁匠晶晶", Position: pos, UnitNumber: 7,
	}), render.Options{TilePixels: 24})
	if err != nil {
		t.Fatalf("render Chinese display_name failed: %v", err)
	}
	if !bytes.Equal(rawChineseDisplay, rawFallbackID) {
		t.Fatal("non-ASCII DisplayName must fall back cleanly to ActorID in 5x7 ASCII bitmap font")
	}
}
