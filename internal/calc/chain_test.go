package calc

import (
	"strings"
	"testing"
)

func findChainNode(t *testing.T, nodes []ChainNode, item string) ChainNode {
	t.Helper()
	for _, n := range nodes {
		if n.Item == item {
			return n
		}
	}
	t.Fatalf("chain node %q not found in %+v", item, nodes)
	return ChainNode{}
}

func TestCalcChain_SharedIntermediateAggregationOnNauvis(t *testing.T) {
	eng := loadSampleEngine(t)

	// shared-gadget (1/s) needs:
	//   2 iron-gear-wheel/s -> 4 iron-plate/s
	//   1 iron-plate/s directly
	//   1 electronic-circuit/s -> 1 iron-plate/s + 3 copper-cable/s (1.5x elec-plant +50% prod? Let's verify!)
	// Note: electromagnetic-plant has +50% base productivity on "electronics" category!
	// electronic-circuit (electronics): outputPerCycle = 1 * 1.5 = 1.5 => 1/s needs 2/3 cycles/s:
	//   iron-plate from circuit = 2/3 /s
	//   copper-cable from circuit = 2.0 /s
	// Total iron-plate demand = 4 + 1 + 2/3 = 17/3 = 5.6666666667 /s, in ONE aggregated node!
	res, err := eng.CalcChain(ChainRequest{
		TargetItem:   "shared-gadget",
		TargetPerSec: 1.0,
		Planet:       "nauvis",
	})
	if err != nil {
		t.Fatalf("CalcChain(shared-gadget, nauvis) failed: %v", err)
	}
	if res.Approximate {
		t.Fatalf("expected exact DAG, got Approximate=true")
	}
	if len(res.Unresolved) != 0 {
		t.Fatalf("expected 0 unresolved items on nauvis, got %v", res.Unresolved)
	}

	plateCount := 0
	for _, n := range res.Nodes {
		if n.Item == "iron-plate" {
			plateCount++
		}
	}
	if plateCount != 1 {
		t.Fatalf("expected exactly 1 aggregated iron-plate node, got %d", plateCount)
	}

	plate := findChainNode(t, res.Nodes, "iron-plate")
	assertClose(t, plate.DemandPerSec, 4.0+1.0+(2.0/3.0), 1e-6, "aggregated iron-plate demand")

	ore := findChainNode(t, res.Nodes, "iron-ore")
	if ore.SourceKind != "mining" || ore.Machine != "big-mining-drill" {
		t.Fatalf("expected iron-ore mined by big-mining-drill, got %+v", ore)
	}
}

func TestCalcChain_VulcanusLavaFoundryAndIntrinsicProductivity(t *testing.T) {
	eng := loadSampleEngine(t)

	// On Vulcanus, force casting-iron for iron-plate:
	// casting-iron in foundry (+50% prod): 20 molten-iron -> 2*1.5 = 3 iron-plate.
	// Target 3 iron-plate/s -> 1 cycle/s -> 20 molten-iron/s.
	// molten-iron-from-lava in foundry (+50% prod): 500 lava + 1 calcite -> 250*1.5 = 375 molten-iron.
	// 20 molten-iron/s -> (20/375) cycles/s -> lava = 500*(20/375) = 26.666667/s, calcite = 20/375/s.
	res, err := eng.CalcChain(ChainRequest{
		TargetItem:   "iron-plate",
		TargetPerSec: 3.0,
		Planet:       "vulcanus",
		RecipeSelections: map[string]string{
			"item:iron-plate": "casting-iron",
		},
	})
	if err != nil {
		t.Fatalf("CalcChain(iron-plate, vulcanus) failed: %v", err)
	}
	if len(res.Unresolved) != 0 {
		t.Fatalf("expected 0 unresolved items on vulcanus, got %v", res.Unresolved)
	}
	lava := findChainNode(t, res.Nodes, "lava")
	if lava.SourceKind != "pumping" || lava.Machine != "offshore-pump" {
		t.Fatalf("expected lava pumped by offshore-pump, got %+v", lava)
	}
	assertClose(t, lava.DemandPerSec, 500.0*(20.0/375.0), 1e-6, "lava demand")

	calcite := findChainNode(t, res.Nodes, "calcite")
	if calcite.SourceKind != "mining" {
		t.Fatalf("expected calcite mined on vulcanus, got %+v", calcite)
	}
	assertClose(t, calcite.DemandPerSec, 20.0/375.0, 1e-6, "calcite demand")
}

func TestCalcChain_FulgoraScrapRecyclingAndSelfReferenceFilter(t *testing.T) {
	eng := loadSampleEngine(t)

	// Without AllowRecycling: holmium-ore is unresolved on Fulgora.
	noRecycle, err := eng.CalcChain(ChainRequest{
		TargetItem:     "holmium-plate",
		TargetPerSec:   1.0,
		Planet:         "fulgora",
		AllowRecycling: false,
	})
	if err != nil {
		t.Fatalf("CalcChain(holmium-plate, no recycle) failed: %v", err)
	}
	holmiumNoRec := findChainNode(t, noRecycle.Nodes, "holmium-ore")
	if holmiumNoRec.SourceKind != "unresolved" {
		t.Fatalf("expected holmium-ore unresolved when allow_recycling=false, got %+v", holmiumNoRec)
	}

	// With AllowRecycling=true: holmium-ore resolves via scrap-recycling (NOT holmium-ore-recycling!),
	// heavy-oil is pumped from Fulgora's oil-ocean-shallow tile, and scrap is mined!
	withRecycle, err := eng.CalcChain(ChainRequest{
		TargetItem:     "holmium-plate",
		TargetPerSec:   1.5, // foundry (+50% prod) produces 1.5 per cycle -> 1 cycle/s -> 2 holmium-ore/s
		Planet:         "fulgora",
		AllowRecycling: true,
	})
	if err != nil {
		t.Fatalf("CalcChain(holmium-plate, allow recycle) failed: %v", err)
	}
	if len(withRecycle.Unresolved) != 0 {
		t.Fatalf("expected 0 unresolved items on fulgora with recycling, got %v", withRecycle.Unresolved)
	}
	holmiumRec := findChainNode(t, withRecycle.Nodes, "holmium-ore")
	if holmiumRec.SourceKind != "recycling" || holmiumRec.Recipe != "scrap-recycling" {
		t.Fatalf("expected scrap-recycling for holmium-ore, got %+v", holmiumRec)
	}
	// 2 holmium-ore/s at 0.01/scrap => 200 scrap/s!
	scrap := findChainNode(t, withRecycle.Nodes, "scrap")
	if scrap.SourceKind != "mining" {
		t.Fatalf("expected scrap mining on fulgora, got %+v", scrap)
	}
	assertClose(t, scrap.DemandPerSec, 200.0, 1e-6, "scrap demand")

	heavyOil := findChainNode(t, withRecycle.Nodes, "heavy-oil")
	if heavyOil.SourceKind != "pumping" {
		t.Fatalf("expected heavy-oil pumped on fulgora, got %+v", heavyOil)
	}

	// Self-referencing recycling recipe alone must remain unresolved even when AllowRecycling=true.
	selfOnly, err := eng.CalcChain(ChainRequest{
		TargetItem:     "self-only-consumer",
		TargetPerSec:   1.0,
		AllowRecycling: true,
	})
	if err != nil {
		t.Fatalf("CalcChain(self-only-consumer) failed: %v", err)
	}
	selfItem := findChainNode(t, selfOnly.Nodes, "self-only-item")
	if selfItem.SourceKind != "unresolved" {
		t.Fatalf("self-referencing recycling must be filtered out, got %+v", selfItem)
	}
}

func TestCalcChain_GlebaSpoilageAndZeroGravityFiltering(t *testing.T) {
	eng := loadSampleEngine(t)

	// On Gleba: iron-ore does NOT autoplace AND metallic-asteroid-crushing requires zero-gravity crusher.
	// So iron-ore MUST fall through to spoilage from iron-bacteria!
	glebaIron, err := eng.CalcChain(ChainRequest{
		TargetItem:   "iron-plate",
		TargetPerSec: 1.0,
		Planet:       "gleba",
	})
	if err != nil {
		t.Fatalf("CalcChain(iron-plate, gleba) failed: %v", err)
	}
	ore := findChainNode(t, glebaIron.Nodes, "iron-ore")
	if ore.SourceKind != "spoil" || ore.Recipe != "iron-bacteria" {
		t.Fatalf("expected iron-ore on gleba to resolve via iron-bacteria spoilage, got %+v", ore)
	}
	assertClose(t, ore.DemandPerSec, 1.0, 1e-6, "iron-ore demand")
	bacteria := findChainNode(t, glebaIron.Nodes, "iron-bacteria")
	assertClose(t, bacteria.DemandPerSec, 1.0, 1e-6, "1:1 spoilage input demand")

	// Space-only metal on a planet has ONLY crusher recipe -> unresolved with explicit reason.
	spaceMetal, err := eng.CalcChain(ChainRequest{
		TargetItem:   "space-metal-user",
		TargetPerSec: 1.0,
		Planet:       "nauvis",
	})
	if err != nil {
		t.Fatalf("CalcChain(space-metal-user, nauvis) failed: %v", err)
	}
	metal := findChainNode(t, spaceMetal.Nodes, "space-only-metal")
	if metal.SourceKind != "unresolved" || !strings.Contains(strings.ToLower(metal.Note), "space") {
		t.Fatalf("expected space-only-metal unresolved with space-platform note, got %+v", metal)
	}
}

func TestCalcChain_BarrelExclusionAndCycleBreaking(t *testing.T) {
	eng := loadSampleEngine(t)

	// Barrel empty/fill loops must never resolve crude-oil as a real source.
	crudeRes, err := eng.CalcChain(ChainRequest{
		TargetItem:   "crude-oil-consumer",
		TargetPerSec: 1.0,
		Planet:       "nauvis",
	})
	if err != nil {
		t.Fatalf("CalcChain(crude-oil-consumer) failed: %v", err)
	}
	crude := findChainNode(t, crudeRes.Nodes, "crude-oil")
	if crude.SourceKind != "unresolved" || !strings.Contains(strings.ToLower(crude.Note), "barrel") {
		t.Fatalf("expected crude-oil unresolved with barrel note, got %+v", crude)
	}

	// Genuine cycle (cycle-a <-> cycle-b) must break gracefully and set Approximate=true.
	cycRes, err := eng.CalcChain(ChainRequest{
		TargetItem:   "cycle-root",
		TargetPerSec: 1.0,
	})
	if err != nil {
		t.Fatalf("CalcChain(cycle-root) failed: %v", err)
	}
	if !cycRes.Approximate {
		t.Fatalf("expected Approximate=true for genuine cycle")
	}
	if len(cycRes.Nodes) != 3 {
		t.Fatalf("expected all 3 cycle nodes emitted, got %d: %+v", len(cycRes.Nodes), cycRes.Nodes)
	}
	if len(cycRes.Warnings) == 0 {
		t.Fatalf("expected cycle warning in Warnings")
	}

	// Tile pumping beats both empty-water-barrel and ice-melting on Nauvis.
	waterRes, err := eng.CalcChain(ChainRequest{
		TargetItem:   "water-consumer",
		TargetPerSec: 1.0,
		Planet:       "nauvis",
	})
	if err != nil {
		t.Fatalf("CalcChain(water-consumer, nauvis) failed: %v", err)
	}
	water := findChainNode(t, waterRes.Nodes, "water")
	if water.SourceKind != "pumping" {
		t.Fatalf("expected water pumped on nauvis, got %+v", water)
	}
}

func TestCalcChain_MiningRequiredFluidOverridesAndDepthLimit(t *testing.T) {
	eng := loadSampleEngine(t)

	// Uranium ore mining requires sulfuric-acid fluid; on Nauvis sulfuric-acid-geyser doesn't autoplace -> unresolved fluid child.
	uraniumRes, err := eng.CalcChain(ChainRequest{
		TargetItem:   "uranium-ore",
		TargetPerSec: 2.0,
		Planet:       "nauvis",
	})
	if err != nil {
		t.Fatalf("CalcChain(uranium-ore, nauvis) failed: %v", err)
	}
	uNode := findChainNode(t, uraniumRes.Nodes, "uranium-ore")
	if uNode.SourceKind != "mining" {
		t.Fatalf("expected uranium-ore mined on nauvis, got %+v", uNode)
	}
	saNode := findChainNode(t, uraniumRes.Nodes, "sulfuric-acid")
	if saNode.SourceKind != "unresolved" {
		t.Fatalf("expected sulfuric-acid unresolved on nauvis (geyser is on vulcanus), got %+v", saNode)
	}
	assertClose(t, saNode.DemandPerSec, 20.0, 1e-6, "sulfuric-acid required_fluid demand")

	// Explicit RecipeSelections overrides mining with spoilage even on Nauvis.
	spoilOverride, err := eng.CalcChain(ChainRequest{
		TargetItem:   "iron-plate",
		TargetPerSec: 1.0,
		Planet:       "nauvis",
		RecipeSelections: map[string]string{
			"item:iron-ore": "iron-bacteria",
		},
	})
	if err != nil {
		t.Fatalf("CalcChain spoilage override failed: %v", err)
	}
	oreNode := findChainNode(t, spoilOverride.Nodes, "iron-ore")
	if oreNode.SourceKind != "spoil" || oreNode.Recipe != "iron-bacteria" {
		t.Fatalf("expected explicit spoilage override, got %+v", oreNode)
	}

	// Explicit RecipeSelections can force recycling even when AllowRecycling=false.
	recOverride, err := eng.CalcChain(ChainRequest{
		TargetItem:     "holmium-plate",
		TargetPerSec:   1.5,
		Planet:         "fulgora",
		AllowRecycling: false,
		RecipeSelections: map[string]string{
			"holmium-ore": "scrap-recycling",
		},
	})
	if err != nil {
		t.Fatalf("CalcChain recycling override failed: %v", err)
	}
	hNode := findChainNode(t, recOverride.Nodes, "holmium-ore")
	if hNode.SourceKind != "recycling" || hNode.Recipe != "scrap-recycling" {
		t.Fatalf("expected explicit recycling override, got %+v", hNode)
	}

	// Invalid RecipeSelections fails fast.
	if _, err := eng.CalcChain(ChainRequest{
		TargetItem:   "iron-plate",
		TargetPerSec: 1.0,
		RecipeSelections: map[string]string{
			"item:iron-ore": "iron-gear-wheel",
		},
	}); err == nil {
		t.Fatalf("expected error for invalid recipe_selections override")
	}

	// MaxDepth stops expansion cleanly and marks deep leaf unresolved with max_depth note.
	shallow, err := eng.CalcChain(ChainRequest{
		TargetItem:   "shared-gadget",
		TargetPerSec: 1.0,
		Planet:       "nauvis",
		MaxDepth:     1,
	})
	if err != nil {
		t.Fatalf("CalcChain maxDepth=1 failed: %v", err)
	}
	ironOreCut := findChainNode(t, shallow.Nodes, "iron-ore")
	if ironOreCut.SourceKind != "unresolved" || !strings.Contains(ironOreCut.Note, "max_depth") {
		t.Fatalf("expected iron-ore cut off by max_depth, got %+v", ironOreCut)
	}

	// TargetItem may also be a recipe name distinct from its primary product (e.g. casting-iron).
	byRecipe, err := eng.CalcChain(ChainRequest{
		TargetItem:   "casting-iron",
		TargetPerSec: 3.0,
		Planet:       "vulcanus",
	})
	if err != nil {
		t.Fatalf("CalcChain(casting-iron) failed: %v", err)
	}
	root := findChainNode(t, byRecipe.Nodes, "iron-plate")
	if root.Recipe != "casting-iron" || root.Machine != "foundry" {
		t.Fatalf("expected casting-iron root in foundry, got %+v", root)
	}
}
