package calc

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBlueprint_RoundTripAndSummaryWithCollisionBoxes(t *testing.T) {
	eng := loadSampleEngine(t)

	raw := map[string]any{
		"blueprint": map[string]any{
			"item":    "blueprint",
			"label":   "Vulcanus Foundry Block",
			"version": uint64(562954248388608), // Factorio 2.1.28 packed uint64
			"snap-to-grid": map[string]any{
				"x": 16,
				"y": 16,
			},
			"entities": []any{
				map[string]any{
					"entity_number": 1,
					"name":          "assembling-machine-3",
					"position":      map[string]any{"x": 0.0, "y": 0.0},
				},
				map[string]any{
					"entity_number": 2,
					"name":          "crusher",
					"direction":     4, // East (90 deg rotation swaps collision_box [-0.7..0.7]x[-1.2..1.2] -> [-1.2..1.2]x[-0.7..0.7])
					"position":      map[string]any{"x": 4.0, "y": 0.0},
				},
			},
			"tiles": []any{
				map[string]any{
					"name":     "foundation",
					"position": map[string]any{"x": 0, "y": 0},
				},
				map[string]any{
					"name":     "foundation",
					"position": map[string]any{"x": 1, "y": 0},
				},
			},
		},
	}

	encoded, err := eng.EncodeBlueprint(raw)
	if err != nil {
		t.Fatalf("EncodeBlueprint failed: %v", err)
	}
	if !strings.HasPrefix(encoded, "0") {
		t.Fatalf("expected version prefix '0', got %q", encoded[:1])
	}

	summary, err := eng.DecodeBlueprint(encoded, true)
	if err != nil {
		t.Fatalf("DecodeBlueprint failed: %v", err)
	}
	if summary.Label != "Vulcanus Foundry Block" {
		t.Fatalf("unexpected label: %q", summary.Label)
	}
	if summary.Version != 562954248388608 {
		t.Fatalf("64-bit version precision lost: got %d, want 562954248388608", summary.Version)
	}
	if summary.EntityCount != 2 || summary.TileCount != 2 {
		t.Fatalf("unexpected counts: entities=%d tiles=%d", summary.EntityCount, summary.TileCount)
	}
	if summary.EntityCounts["assembling-machine-3"] != 1 || summary.EntityCounts["crusher"] != 1 {
		t.Fatalf("unexpected entity counts: %+v", summary.EntityCounts)
	}
	if summary.TileCounts["foundation"] != 2 {
		t.Fatalf("unexpected tile counts: %+v", summary.TileCounts)
	}
	if summary.SnapToGrid["x"] != 16 || summary.SnapToGrid["y"] != 16 {
		t.Fatalf("unexpected snap_to_grid: %+v", summary.SnapToGrid)
	}
	// assembler-3 at (0,0) -> x=[-1.2, 1.2], y=[-1.2, 1.2]
	// rotated crusher at (4,0) -> x=[4-1.2, 4+1.2]=[2.8, 5.2], y=[-0.7, 0.7]
	// tiles at (0,0),(1,0) -> x=[0, 2], y=[0, 1]
	// Combined bbox: x=[-1.2, 5.2] (width=6.4), y=[-1.2, 1.2] (height=2.4)
	assertClose(t, summary.Width, 6.4, 1e-6, "Width")
	assertClose(t, summary.Height, 2.4, 1e-6, "Height")
	if summary.Raw == nil {
		t.Fatalf("expected Raw populated when includeRaw=true")
	}

	// Re-encode decoded Raw and verify lossless semantic equivalence.
	reencoded, err := eng.EncodeBlueprint(summary.Raw)
	if err != nil {
		t.Fatalf("re-encode failed: %v", err)
	}
	summary2, err := eng.DecodeBlueprint(reencoded, true)
	if err != nil {
		t.Fatalf("re-decode failed: %v", err)
	}
	b1, _ := json.Marshal(summary.Raw)
	b2, _ := json.Marshal(summary2.Raw)
	if string(b1) != string(b2) {
		t.Fatalf("round-trip JSON mismatch:\n%s\nvs\n%s", string(b1), string(b2))
	}

	// includeRaw=false omits Raw.
	compact, err := eng.DecodeBlueprint(encoded, false)
	if err != nil {
		t.Fatalf("compact DecodeBlueprint failed: %v", err)
	}
	if compact.Raw != nil {
		t.Fatalf("expected Raw=nil when includeRaw=false")
	}
}

func TestBlueprint_InvalidInputsRejected(t *testing.T) {
	if _, err := DecodeBlueprint("", false); err == nil {
		t.Fatalf("expected error on empty blueprint")
	}
	if _, err := DecodeBlueprint("1eNq", false); err == nil || !strings.Contains(err.Error(), "version") {
		t.Fatalf("expected version prefix error, got: %v", err)
	}
	if _, err := DecodeBlueprint("0not-valid-base64!!!", false); err == nil {
		t.Fatalf("expected base64 decode error")
	}
	if _, err := DecodeBlueprint("0YWJjZGVm", false); err == nil {
		t.Fatalf("expected zlib inflate error")
	}
	if _, err := EncodeBlueprint(nil); err == nil {
		t.Fatalf("expected error on nil raw blueprint")
	}
}

func TestBlueprint_StandaloneFallbackAndBlueprintBook(t *testing.T) {
	bookRaw := map[string]any{
		"blueprint_book": map[string]any{
			"item":    "blueprint-book",
			"label":   "Starter Book",
			"version": uint64(562954248388608),
			"blueprints": []any{
				map[string]any{
					"index": 0,
					"blueprint": map[string]any{
						"item": "blueprint",
						"entities": []any{
							map[string]any{"entity_number": 1, "name": "transport-belt", "position": map[string]any{"x": 0, "y": 0}},
							map[string]any{"entity_number": 2, "name": "transport-belt", "position": map[string]any{"x": 2, "y": 1}},
						},
					},
				},
			},
		},
	}

	encoded, err := EncodeBlueprint(bookRaw)
	if err != nil {
		t.Fatalf("EncodeBlueprint(book) failed: %v", err)
	}
	summary, err := DecodeBlueprint(encoded, false)
	if err != nil {
		t.Fatalf("DecodeBlueprint(book) failed: %v", err)
	}
	if summary.Label != "Starter Book" || summary.EntityCount != 2 || summary.EntityCounts["transport-belt"] != 2 {
		t.Fatalf("unexpected blueprint book summary: %+v", summary)
	}
	// Fallback 1x1 boxes at (0,0) and (2,1) span [-0.5..2.5] x [-0.5..1.5] = 3.0 x 2.0.
	assertClose(t, summary.Width, 3.0, 1e-6, "standalone fallback width")
	assertClose(t, summary.Height, 2.0, 1e-6, "standalone fallback height")

	// Empty blueprint has 0x0 dimensions.
	emptyEncoded, err := EncodeBlueprint(map[string]any{"blueprint": map[string]any{"item": "blueprint"}})
	if err != nil {
		t.Fatalf("EncodeBlueprint(empty) failed: %v", err)
	}
	emptySum, err := DecodeBlueprint(emptyEncoded, false)
	if err != nil {
		t.Fatalf("DecodeBlueprint(empty) failed: %v", err)
	}
	if emptySum.Width != 0 || emptySum.Height != 0 || emptySum.EntityCount != 0 {
		t.Fatalf("expected 0x0 empty blueprint, got %+v", emptySum)
	}
}
