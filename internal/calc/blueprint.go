package calc

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strings"
)

const (
	blueprintVersionPrefix byte = '0'
	// maxBlueprintJSONBytes caps inflated blueprint JSON size to prevent zip-bomb OOMs.
	maxBlueprintJSONBytes = 64 * 1024 * 1024
)

type bpBounds struct {
	initialized bool
	minX        float64
	minY        float64
	maxX        float64
	maxY        float64
}

func (b *bpBounds) expand(x0, y0, x1, y1 float64) {
	if !b.initialized {
		b.initialized = true
		b.minX, b.minY, b.maxX, b.maxY = x0, y0, x1, y1
		return
	}
	b.minX = math.Min(b.minX, x0)
	b.minY = math.Min(b.minY, y0)
	b.maxX = math.Max(b.maxX, x1)
	b.maxY = math.Max(b.maxY, y1)
}

func (b *bpBounds) dimensions() (float64, float64) {
	if !b.initialized {
		return 0, 0
	}
	return b.maxX - b.minX, b.maxY - b.minY
}

// DecodeBlueprint decodes a Factorio blueprint string (`0` + base64 + zlib JSON)
// without prototype collision-box metadata (using 1x1 default entity footprints).
func DecodeBlueprint(bpString string, includeRaw bool) (BlueprintSummary, error) {
	return decodeBlueprintWithBoxes(bpString, includeRaw, nil)
}

// EncodeBlueprint encodes a Factorio blueprint JSON object into a lossless `0...` blueprint string.
func EncodeBlueprint(raw map[string]any) (string, error) {
	if len(raw) == 0 {
		return "", fmt.Errorf("blueprint payload must be a non-empty object")
	}
	jsonBytes, err := json.Marshal(raw)
	if err != nil {
		return "", fmt.Errorf("marshal blueprint JSON: %w", err)
	}

	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write(jsonBytes); err != nil {
		_ = zw.Close()
		return "", fmt.Errorf("compress blueprint payload: %w", err)
	}
	if err := zw.Close(); err != nil {
		return "", fmt.Errorf("finalize blueprint compression: %w", err)
	}
	return string(blueprintVersionPrefix) + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

func decodeBlueprintWithBoxes(bpString string, includeRaw bool, entityBoxes map[string]collisionBox) (BlueprintSummary, error) {
	trimmed := strings.TrimSpace(bpString)
	if len(trimmed) < 2 {
		return BlueprintSummary{}, fmt.Errorf("blueprint string is too short")
	}
	if trimmed[0] != blueprintVersionPrefix {
		return BlueprintSummary{}, fmt.Errorf("unsupported blueprint version byte %q (expected %q)", trimmed[0], blueprintVersionPrefix)
	}

	compressed, err := base64.StdEncoding.DecodeString(trimmed[1:])
	if err != nil {
		return BlueprintSummary{}, fmt.Errorf("decode blueprint base64 payload: %w", err)
	}
	zr, err := zlib.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return BlueprintSummary{}, fmt.Errorf("open blueprint zlib stream: %w", err)
	}
	inflated, readErr := io.ReadAll(io.LimitReader(zr, maxBlueprintJSONBytes+1))
	closeErr := zr.Close()
	if readErr != nil {
		return BlueprintSummary{}, fmt.Errorf("inflate blueprint payload: %w", readErr)
	}
	if closeErr != nil {
		return BlueprintSummary{}, fmt.Errorf("close blueprint zlib stream: %w", closeErr)
	}
	if len(inflated) > maxBlueprintJSONBytes {
		return BlueprintSummary{}, fmt.Errorf("inflated blueprint JSON exceeds maximum allowed size")
	}

	dec := json.NewDecoder(bytes.NewReader(inflated))
	dec.UseNumber()
	var raw map[string]any
	if err := dec.Decode(&raw); err != nil {
		return BlueprintSummary{}, fmt.Errorf("decode blueprint JSON: %w", err)
	}

	summary := summarizeBlueprintObject(raw, entityBoxes)
	if includeRaw {
		summary.Raw = raw
	}
	return summary, nil
}

func summarizeBlueprintObject(raw map[string]any, entityBoxes map[string]collisionBox) BlueprintSummary {
	summary := BlueprintSummary{
		EntityCounts: make(map[string]int),
		TileCounts:   make(map[string]int),
	}
	var bounds bpBounds

	if bp := getMap(raw, "blueprint"); bp != nil {
		summary.Label = getString(bp, "label")
		if v, ok := toUint64(bp["version"]); ok {
			summary.Version = v
		}
		summary.SnapToGrid = extractSnapToGrid(bp)
		accumulateBlueprintContents(bp, entityBoxes, &summary, &bounds)
	} else if book := getMap(raw, "blueprint_book"); book != nil {
		summary.Label = getString(book, "label")
		if v, ok := toUint64(book["version"]); ok {
			summary.Version = v
		}
		accumulateBlueprintBook(book, entityBoxes, &summary, &bounds)
	}

	summary.Width, summary.Height = bounds.dimensions()
	if len(summary.EntityCounts) == 0 {
		summary.EntityCounts = nil
	}
	if len(summary.TileCounts) == 0 {
		summary.TileCounts = nil
	}
	return summary
}

func accumulateBlueprintBook(book map[string]any, entityBoxes map[string]collisionBox, summary *BlueprintSummary, bounds *bpBounds) {
	for _, elem := range getSlice(book, "blueprints") {
		entry, ok := elem.(map[string]any)
		if !ok {
			continue
		}
		if bp := getMap(entry, "blueprint"); bp != nil {
			accumulateBlueprintContents(bp, entityBoxes, summary, bounds)
		}
		if nested := getMap(entry, "blueprint_book"); nested != nil {
			accumulateBlueprintBook(nested, entityBoxes, summary, bounds)
		}
	}
}

func accumulateBlueprintContents(bp map[string]any, entityBoxes map[string]collisionBox, summary *BlueprintSummary, bounds *bpBounds) {
	for _, elem := range getSlice(bp, "entities") {
		ent, ok := elem.(map[string]any)
		if !ok {
			continue
		}
		name := getString(ent, "name")
		if name == "" {
			continue
		}
		summary.EntityCount++
		summary.EntityCounts[name]++
		expandEntityBounds(ent, name, entityBoxes, bounds)
	}

	for _, elem := range getSlice(bp, "tiles") {
		tile, ok := elem.(map[string]any)
		if !ok {
			continue
		}
		name := getString(tile, "name")
		if name == "" {
			continue
		}
		summary.TileCount++
		summary.TileCounts[name]++
		if pos := getMap(tile, "position"); pos != nil {
			x, okX := getFloat(pos, "x")
			y, okY := getFloat(pos, "y")
			if okX && okY {
				bounds.expand(x, y, x+1, y+1)
			}
		}
	}
}

func expandEntityBounds(ent map[string]any, name string, entityBoxes map[string]collisionBox, bounds *bpBounds) {
	pos := getMap(ent, "position")
	if pos == nil {
		return
	}
	px, okX := getFloat(pos, "x")
	py, okY := getFloat(pos, "y")
	if !okX || !okY {
		return
	}

	box, hasBox := entityBoxes[name]
	if !hasBox {
		bounds.expand(px-0.5, py-0.5, px+0.5, py+0.5)
		return
	}
	dir, _ := getInt(ent, "direction")
	box = rotateCollisionBox(box, dir)
	bounds.expand(px+box.MinX, py+box.MinY, px+box.MaxX, py+box.MaxY)
}

// rotateCollisionBox rotates an entity collision box for Factorio 2.0/2.1 16-way directions
// (0=N, 4=E, 8=S, 12=W). Quarter turns (East/West) swap X and Y extents.
func rotateCollisionBox(box collisionBox, direction int) collisionBox {
	norm := ((direction % 16) + 16) % 16
	switch norm {
	case 4: // 90 deg clockwise (East): (x, y) -> (-y, x)
		return collisionBox{MinX: -box.MaxY, MinY: box.MinX, MaxX: -box.MinY, MaxY: box.MaxX}
	case 8: // 180 deg (South): (x, y) -> (-x, -y)
		return collisionBox{MinX: -box.MaxX, MinY: -box.MaxY, MaxX: -box.MinX, MaxY: -box.MinY}
	case 12: // 270 deg clockwise (West): (x, y) -> (y, -x)
		return collisionBox{MinX: box.MinY, MinY: -box.MaxX, MaxX: box.MaxY, MaxY: -box.MinX}
	default:
		return box
	}
}

func extractSnapToGrid(bp map[string]any) map[string]int {
	snap := getMap(bp, "snap-to-grid")
	if snap == nil {
		snap = getMap(bp, "snap_to_grid")
	}
	if snap == nil {
		return nil
	}
	x, okX := getInt(snap, "x")
	y, okY := getInt(snap, "y")
	if !okX || !okY {
		return nil
	}
	return map[string]int{"x": x, "y": y}
}

func buildEntityCollisionBoxes(raw DataRaw) map[string]collisionBox {
	boxes := make(map[string]collisionBox)
	for _, protoType := range sortedMapKeys(raw) {
		for _, name := range sortedMapKeys(raw[protoType]) {
			if box, ok := parseCollisionBox(raw[protoType][name]); ok {
				boxes[name] = box
			}
		}
	}
	return boxes
}
