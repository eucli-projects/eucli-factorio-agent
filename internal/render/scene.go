package render

import (
	"bytes"
	"encoding/json"
)

const (
	// DefaultTilePixels is the default per-tile rendering size in pixels.
	DefaultTilePixels = 24
	// MinTilePixels is the minimum supported tile size in pixels.
	MinTilePixels = 12
	// MaxTilePixels is the maximum supported tile size in pixels.
	MaxTilePixels = 48
	// MaxSceneTiles is the maximum allowed tile dimension per axis.
	MaxSceneTiles = 64
)

// Point represents a 2D world coordinate in tiles.
type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// TileCoord represents an integer tile coordinate.
type TileCoord struct {
	X int `json:"x"`
	Y int `json:"y"`
}

// SceneBox represents an entity's world-space axis-aligned bounding box.
type SceneBox struct {
	X1 float64 `json:"x1"`
	Y1 float64 `json:"y1"`
	X2 float64 `json:"x2"`
	Y2 float64 `json:"y2"`
}

// SceneEntity describes one charted in-game entity for top-down engineering rendering.
type SceneEntity struct {
	Name      string   `json:"name"`
	Type      string   `json:"type"`
	Category  string   `json:"category"`
	GhostName string   `json:"ghost_name,omitempty"`
	Position  Point    `json:"position"`
	Box       SceneBox `json:"box"`
	Direction int      `json:"direction"`
	Force     string   `json:"force,omitempty"`
	Status    string   `json:"status,omitempty"`
	Recipe    string   `json:"recipe,omitempty"`
}

// SceneSlot describes a reserved inserter pickup/drop or mining-drill drop tile.
type SceneSlot struct {
	X    int    `json:"x"`
	Y    int    `json:"y"`
	Kind string `json:"kind"` // "pickup" | "drop"
}

// SceneActor describes a living charted AI engineer character inside the scene.
type SceneActor struct {
	ActorID     string `json:"actor_id"`
	DisplayName string `json:"display_name,omitempty"`
	Label       string `json:"label,omitempty"`
	Position    Point  `json:"position"`
	UnitNumber  uint64 `json:"unit_number,omitempty"`
}

// LuaSlice unmarshals either a JSON array [...] or an empty Lua table `{}` produced by
// Factorio 2.1's helpers.table_to_json.
type LuaSlice[T any] []T

// UnmarshalJSON decodes a JSON array, null, or empty object `{}` cleanly into a Go slice.
func (s *LuaSlice[T]) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("{}")) {
		*s = nil
		return nil
	}
	var items []T
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return err
	}
	*s = items
	return nil
}

// VisualScene is the structured world snapshot returned by mod action `world_visual_scene`.
type VisualScene struct {
	Surface       string                `json:"surface"`
	Force         string                `json:"force"`
	AsOfTick      uint64                `json:"as_of_tick"`
	WorldRev      uint64                `json:"world_rev"`
	Center        Point                 `json:"center"`
	Origin        TileCoord             `json:"origin"`
	Width         int                   `json:"width"`
	Height        int                   `json:"height"`
	ChartedTiles  int                   `json:"charted_tiles"`
	FogTiles      int                   `json:"fog_tiles"`
	Tiles         LuaSlice[string]      `json:"tiles"`
	Entities      LuaSlice[SceneEntity] `json:"entities"`
	ReservedSlots LuaSlice[SceneSlot]   `json:"reserved_slots"`
	Actors        LuaSlice[SceneActor]  `json:"actors"`
}

// Options controls visual styling of the top-down schematic PNG renderer.
// Nil boolean pointers default to true so grid lines, coordinate rulers, and the legend
// are enabled out of the box for maximum AI & human readability.
type Options struct {
	TilePixels int
	ShowGrid   *bool
	ShowCoords *bool
	ShowLegend *bool
}

// ResolvedOptions contains concrete clamped rendering options with defaults applied.
type ResolvedOptions struct {
	TilePixels int
	ShowGrid   bool
	ShowCoords bool
	ShowLegend bool
}

// BoolPtr allocates a pointer to v for optional boolean flag fields.
func BoolPtr(v bool) *bool {
	return &v
}

// ResolveOptions applies defaults (TilePixels=24, ShowGrid=true, ShowCoords=true, ShowLegend=true)
// and clamps TilePixels to [12, 48].
func ResolveOptions(opts Options) ResolvedOptions {
	tp := opts.TilePixels
	if tp <= 0 {
		tp = DefaultTilePixels
	}
	if tp < MinTilePixels {
		tp = MinTilePixels
	}
	if tp > MaxTilePixels {
		tp = MaxTilePixels
	}
	grid := true
	if opts.ShowGrid != nil {
		grid = *opts.ShowGrid
	}
	coords := true
	if opts.ShowCoords != nil {
		coords = *opts.ShowCoords
	}
	legend := true
	if opts.ShowLegend != nil {
		legend = *opts.ShowLegend
	}
	return ResolvedOptions{
		TilePixels: tp,
		ShowGrid:   grid,
		ShowCoords: coords,
		ShowLegend: legend,
	}
}
