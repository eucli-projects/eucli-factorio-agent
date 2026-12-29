package calc

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestEngine_LookupSummarizeAndDeterministicSnapshot(t *testing.T) {
	eng := loadSampleEngine(t)

	// Compile-time check that *DataEngine satisfies Engine.
	var iface Engine = eng
	if iface.Source().Mode != "static" {
		t.Fatalf("unexpected source mode: %+v", iface.Source())
	}

	t.Run("LookupPrototype field projection", func(t *testing.T) {
		proj, err := iface.LookupPrototype("beacon", "beacon", []string{"distribution_effectivity", "module_slots"})
		if err != nil {
			t.Fatalf("LookupPrototype failed: %v", err)
		}
		if len(proj.Fields) != 2 {
			t.Fatalf("expected 2 projected fields, got %+v", proj.Fields)
		}
		if proj.Fields["distribution_effectivity"] != 1.5 {
			t.Fatalf("unexpected distribution_effectivity: %v", proj.Fields["distribution_effectivity"])
		}
		if _, err := iface.LookupPrototype("beacon", "missing", nil); err == nil {
			t.Fatalf("expected error for missing prototype")
		}
	})

	t.Run("SummarizeRecipe Factoriopedia cross-references", func(t *testing.T) {
		sum, err := iface.SummarizeRecipe("foundation")
		if err != nil {
			t.Fatalf("SummarizeRecipe(foundation) failed: %v", err)
		}
		if sum.Category != "crafting-with-fluid" || sum.EnergySeconds != 30.0 {
			t.Fatalf("unexpected foundation summary header: %+v", sum)
		}
		if !reflect.DeepEqual(sum.Machines, []string{"assembling-machine-2", "assembling-machine-3"}) {
			t.Fatalf("unexpected machines: %v", sum.Machines)
		}
		if !reflect.DeepEqual(sum.UnlockedBy, []string{"foundation"}) {
			t.Fatalf("unexpected unlocked_by: %v", sum.UnlockedBy)
		}
		if sum.Metadata["recycling_recipe"] != "foundation-recycling" {
			t.Fatalf("expected recycling_recipe metadata, got %+v", sum.Metadata)
		}
		if sum.Metadata["enabled_by_default"] != false {
			t.Fatalf("expected enabled_by_default=false, got %+v", sum.Metadata)
		}
		if !reflect.DeepEqual(sum.Metadata["can_be_placed_on"], []string{"lava", "oil-ocean-shallow"}) {
			t.Fatalf("unexpected can_be_placed_on: %+v", sum.Metadata["can_be_placed_on"])
		}
	})

	t.Run("deterministic JSON snapshot across repeated runs", func(t *testing.T) {
		req := ChainRequest{
			TargetItem:   "shared-gadget",
			TargetPerSec: 2.0,
			Planet:       "nauvis",
		}
		first, err := iface.CalcChain(req)
		if err != nil {
			t.Fatalf("CalcChain failed: %v", err)
		}
		firstJSON, err := json.Marshal(first)
		if err != nil {
			t.Fatalf("marshal first failed: %v", err)
		}

		for i := 0; i < 20; i++ {
			fresh := loadSampleEngine(t)
			next, err := fresh.CalcChain(req)
			if err != nil {
				t.Fatalf("run %d CalcChain failed: %v", i, err)
			}
			nextJSON, err := json.Marshal(next)
			if err != nil {
				t.Fatalf("run %d marshal failed: %v", i, err)
			}
			if string(nextJSON) != string(firstJSON) {
				t.Fatalf("non-deterministic output on run %d:\ngot:  %s\nwant: %s", i, string(nextJSON), string(firstJSON))
			}
		}
	})

	t.Run("query helpers consuming, made_in, spoilage_chains", func(t *testing.T) {
		consumers := eng.ListRecipesConsuming("fluid", "molten-iron")
		if !reflect.DeepEqual(consumers, []string{"casting-iron", "casting-iron-gear-wheel", "tungsten-plate"}) {
			t.Fatalf("unexpected molten-iron consumers: %v", consumers)
		}
		foundryRecipes, err := eng.ListRecipesMadeIn("assembling-machine", "foundry")
		if err != nil {
			t.Fatalf("ListRecipesMadeIn(foundry) failed: %v", err)
		}
		if !reflect.DeepEqual(foundryRecipes, []string{"casting-iron", "casting-iron-gear-wheel", "holmium-plate", "molten-iron-from-lava", "tungsten-plate"}) {
			t.Fatalf("unexpected foundry recipes: %v", foundryRecipes)
		}
		chains := eng.ListSpoilageChains()
		if len(chains) != 2 || chains[0].ItemName != "iron-bacteria" || chains[1].ItemName != "yumako-mash" {
			t.Fatalf("unexpected spoilage chains: %+v", chains)
		}
	})
}
