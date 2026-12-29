package calc

import (
	"path/filepath"
	"reflect"
	"testing"
)

func loadSampleEngine(t *testing.T) *DataEngine {
	t.Helper()
	path := filepath.Join("testdata", "sample_data_raw.json")
	eng, err := LoadFromFile(path, SourceInfo{
		Mode:            "static",
		FactorioVersion: "2.1.28",
		Mods:            []string{"base", "space-age", "quality"},
	})
	if err != nil {
		t.Fatalf("LoadFromFile failed: %v", err)
	}
	return eng
}

func TestIndexes_DynamicPrototypeIndexing(t *testing.T) {
	eng := loadSampleEngine(t)
	idx := eng.indexes

	t.Run("crafting categories across machine types", func(t *testing.T) {
		smelting := idx.CraftingCategory["smelting"]
		if len(smelting) != 1 || smelting[0].Type != "furnace" || smelting[0].Name != "electric-furnace" {
			t.Fatalf("unexpected smelting machines: %+v", smelting)
		}
		electronics := idx.CraftingCategory["electronics"]
		if len(electronics) != 1 || electronics[0].Name != "electromagnetic-plant" {
			t.Fatalf("unexpected electronics machines: %+v", electronics)
		}
		crushing := idx.CraftingCategory["crushing"]
		if len(crushing) != 1 || crushing[0].Name != "crusher" {
			t.Fatalf("unexpected crushing machines: %+v", crushing)
		}
	})

	t.Run("resource categories and resource producers", func(t *testing.T) {
		hardDrills := idx.ResourceCategory["hard-solid"]
		if len(hardDrills) != 1 || hardDrills[0].Name != "big-mining-drill" {
			t.Fatalf("unexpected hard-solid drills: %+v", hardDrills)
		}
		sulfuricRes := idx.ResourceProducer["fluid:sulfuric-acid"]
		if !reflect.DeepEqual(sulfuricRes, []string{"sulfuric-acid-geyser"}) {
			t.Fatalf("unexpected sulfuric-acid resources: %v", sulfuricRes)
		}
	})

	t.Run("tile fluid and pumping candidates", func(t *testing.T) {
		if !reflect.DeepEqual(idx.TileFluid["lava"], []string{"lava"}) {
			t.Fatalf("unexpected lava tiles: %v", idx.TileFluid["lava"])
		}
		if len(idx.PumpingCandidates) != 1 || idx.PumpingCandidates[0].Name != "offshore-pump" {
			t.Fatalf("unexpected pumping candidates: %+v", idx.PumpingCandidates)
		}
	})

	t.Run("spoilage producers exclude trigger-only items", func(t *testing.T) {
		if !reflect.DeepEqual(idx.SpoilageProducer["item:iron-ore"], []string{"iron-bacteria"}) {
			t.Fatalf("unexpected iron-ore spoilage: %v", idx.SpoilageProducer["item:iron-ore"])
		}
		if !reflect.DeepEqual(idx.SpoilageProducer["item:spoilage"], []string{"yumako-mash"}) {
			t.Fatalf("unexpected spoilage sources: %v", idx.SpoilageProducer["item:spoilage"])
		}
		for _, srcs := range idx.SpoilageProducer {
			for _, s := range srcs {
				if s == "biter-egg" {
					t.Fatalf("biter-egg has no spoil_result and must not be indexed")
				}
			}
		}
	})

	t.Run("normal producers exclude recycling and barrel loops", func(t *testing.T) {
		holmiumProducers := idx.IngredientProducer["item:holmium-ore"]
		if len(holmiumProducers) != 0 {
			t.Fatalf("holmium-ore should have no normal producers, got: %v", holmiumProducers)
		}
		holmiumRecycling := idx.RecyclingProducer["item:holmium-ore"]
		if !reflect.DeepEqual(holmiumRecycling, []string{"holmium-ore-recycling", "scrap-recycling"}) {
			t.Fatalf("unexpected holmium-ore recycling producers: %v", holmiumRecycling)
		}
		crudeProducers := idx.IngredientProducer["fluid:crude-oil"]
		if len(crudeProducers) != 0 {
			t.Fatalf("barrel empty recipe must not pollute normal producers, got: %v", crudeProducers)
		}
		crudeConsumers := idx.IngredientConsumer["fluid:crude-oil"]
		if !reflect.DeepEqual(crudeConsumers, []string{"crude-oil-consumer"}) {
			t.Fatalf("barrel fill recipe must not pollute normal consumers, got: %v", crudeConsumers)
		}
	})

	t.Run("technology unlock mapping and surface conditions", func(t *testing.T) {
		if !reflect.DeepEqual(idx.RecipeUnlock["foundation"], []string{"foundation"}) {
			t.Fatalf("unexpected foundation unlocks: %v", idx.RecipeUnlock["foundation"])
		}
		conds := idx.MachineSurfaceConditions["assembling-machine:crusher"]
		if len(conds) != 1 || conds[0].Property != "gravity" || !conds[0].HasMin || !conds[0].HasMax || conds[0].Min != 0 || conds[0].Max != 0 {
			t.Fatalf("unexpected crusher surface conditions: %+v", conds)
		}
	})

	t.Run("planet autoplace separates resources from decorative minable entities", func(t *testing.T) {
		vulcanus, err := eng.PlanetResources("vulcanus")
		if err != nil {
			t.Fatalf("PlanetResources(vulcanus) failed: %v", err)
		}
		if !reflect.DeepEqual(vulcanus.PumpableTileFluids, []string{"lava"}) {
			t.Fatalf("unexpected vulcanus fluids: %v", vulcanus.PumpableTileFluids)
		}
		if len(vulcanus.OtherMinableEntities) != 1 || vulcanus.OtherMinableEntities[0].Name != "big-volcanic-rock" {
			t.Fatalf("unexpected other minable entities: %+v", vulcanus.OtherMinableEntities)
		}
		for _, r := range vulcanus.Resources {
			if r.Name == "big-volcanic-rock" || r.Name == "ashland-lichen-tree" {
				t.Fatalf("non-resource entity leaked into vulcanus resources: %+v", r)
			}
		}
	})
}
