package calc

import (
	"fmt"
	"sort"
	"strings"
)

// SpoilageChain describes one item prototype that spoils into another item.
type SpoilageChain struct {
	ItemName    string  `json:"item_name"`
	SpoilTicks  float64 `json:"spoil_ticks"`
	SpoilResult string  `json:"spoil_result"`
}

// DataEngine implements Engine over an in-memory Factorio 2.1 + Space Age data.raw dump.
type DataEngine struct {
	source      SourceInfo
	raw         DataRaw
	indexes     *PrototypeIndexes
	entityBoxes map[string]collisionBox
}

var _ Engine = (*DataEngine)(nil)

// NewEngine parses raw data-raw-dump.json bytes, builds all dynamic prototype indexes,
// and returns a ready-to-use DataEngine implementing Engine.
func NewEngine(rawJSON []byte, src SourceInfo) (*DataEngine, error) {
	raw, err := parseDataRawJSON(rawJSON)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(src.Mode) == "" {
		src.Mode = "static"
	}
	modsCopy := append([]string(nil), src.Mods...)
	src.Mods = modsCopy

	return &DataEngine{
		source:      src,
		raw:         raw,
		indexes:     buildPrototypeIndexes(raw),
		entityBoxes: buildEntityCollisionBoxes(raw),
	}, nil
}

// Source returns a defensive copy of the prototype data provenance metadata.
func (e *DataEngine) Source() SourceInfo {
	out := e.source
	if len(e.source.Mods) > 0 {
		out.Mods = append([]string(nil), e.source.Mods...)
	}
	return out
}

// LookupPrototype looks up a prototype by type and name, optionally projecting only top-level `fields`.
func (e *DataEngine) LookupPrototype(protoType, name string, fields []string) (PrototypeSummary, error) {
	protoType = strings.TrimSpace(protoType)
	name = strings.TrimSpace(name)
	if protoType == "" || name == "" {
		return PrototypeSummary{}, fmt.Errorf("prototype type and name are required")
	}
	bucket, ok := e.raw[protoType]
	if !ok {
		return PrototypeSummary{}, fmt.Errorf("no prototype type %q found in data.raw", protoType)
	}
	proto, ok := bucket[name]
	if !ok {
		return PrototypeSummary{}, fmt.Errorf("no prototype found for type %q, name %q", protoType, name)
	}

	projected := make(map[string]any)
	if len(fields) == 0 {
		for k, v := range proto {
			projected[k] = v
		}
	} else {
		for _, f := range fields {
			if v, exists := proto[f]; exists {
				projected[f] = v
			}
		}
	}
	return PrototypeSummary{
		Type:   protoType,
		Name:   name,
		Fields: projected,
	}, nil
}

// SummarizeRecipe returns a Factoriopedia-style cross-referenced summary of a recipe.
func (e *DataEngine) SummarizeRecipe(name string) (RecipeSummary, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return RecipeSummary{}, fmt.Errorf("recipe name is required")
	}
	rawRecipe, ok := e.raw["recipe"][name]
	if !ok {
		return RecipeSummary{}, fmt.Errorf("no recipe found named %q", name)
	}
	rp := parseRecipeProto(name, rawRecipe)

	ingredients := make([]ItemRate, 0, len(rp.Ingredients))
	for _, ing := range rp.Ingredients {
		ingredients = append(ingredients, ItemRate{Type: ing.Type, Name: ing.Name, Amount: ing.Amount})
	}
	products := make([]ItemRate, 0, len(rp.Results))
	for _, res := range rp.Results {
		products = append(products, ItemRate{Type: res.Type, Name: res.Name, Amount: res.Amount})
	}

	machineRefs := collectCategoryMachines(e.indexes, rp.Categories)
	machines := make([]string, 0, len(machineRefs))
	for _, ref := range machineRefs {
		machines = append(machines, ref.Name)
	}
	machines = dedupSortedStrings(machines)

	unlockedBy := append([]string(nil), e.indexes.RecipeUnlock[name]...)
	metadata := e.buildRecipeMetadata(rp)

	return RecipeSummary{
		Name:          rp.Name,
		Category:      rp.Category,
		EnergySeconds: rp.EnergyRequired,
		Ingredients:   ingredients,
		Products:      products,
		Machines:      machines,
		UnlockedBy:    unlockedBy,
		Metadata:      metadata,
	}, nil
}

func (e *DataEngine) buildRecipeMetadata(rp recipeProto) map[string]any {
	meta := map[string]any{
		"categories":         append([]string(nil), rp.Categories...),
		"enabled_by_default": rp.Enabled,
	}
	if rp.MainProduct != "" {
		meta["main_product"] = rp.MainProduct
	}
	if rp.Subgroup != "" {
		meta["subgroup"] = rp.Subgroup
	}
	recyclingName := rp.Name + "-recycling"
	if _, ok := e.raw["recipe"][recyclingName]; ok {
		meta["recycling_recipe"] = recyclingName
	}

	primaryName := rp.Name
	if len(rp.Results) > 0 {
		primaryName = rp.Results[0].Name
	}
	if itemProto, ok := e.raw["item"][primaryName]; ok {
		if placeTile := getMap(itemProto, "place_as_tile"); placeTile != nil {
			if cond, has := getStringSlice(placeTile, "tile_condition"); has && len(cond) > 0 {
				meta["can_be_placed_on"] = cond
			}
		}
	}
	return meta
}

// DecodeBlueprint decodes a Factorio blueprint string with collision-box-aware dimensions from data.raw.
func (e *DataEngine) DecodeBlueprint(bpString string, includeRaw bool) (BlueprintSummary, error) {
	return decodeBlueprintWithBoxes(bpString, includeRaw, e.entityBoxes)
}

// EncodeBlueprint encodes a Factorio blueprint object into a lossless `0...` blueprint string.
func (e *DataEngine) EncodeBlueprint(raw map[string]any) (string, error) {
	return EncodeBlueprint(raw)
}

// PlanetResources returns autoplaced resources, decorative minables, and pumpable fluids for a planet.
func (e *DataEngine) PlanetResources(planetName string) (PlanetResources, error) {
	pr, ok := e.indexes.PlanetAutoplace[strings.TrimSpace(planetName)]
	if !ok {
		return PlanetResources{}, fmt.Errorf("no planet found named %q", planetName)
	}
	return pr, nil
}

// ListRecipesConsuming returns all non-recycling, non-barrel recipes consuming `itemType:name`.
func (e *DataEngine) ListRecipesConsuming(itemType, name string) []string {
	return append([]string(nil), e.indexes.IngredientConsumer[itemKey(itemType, name)]...)
}

// ListRecipesMadeIn returns all recipes craftable in the specified machine prototype.
func (e *DataEngine) ListRecipesMadeIn(machineType, machineName string) ([]string, error) {
	proto, ok := e.raw[machineType][machineName]
	if !ok {
		return nil, fmt.Errorf("no prototype found for type %q, name %q", machineType, machineName)
	}
	cats, ok := getStringSlice(proto, "crafting_categories")
	if !ok || len(cats) == 0 {
		return nil, fmt.Errorf("prototype %q:%q has no crafting_categories", machineType, machineName)
	}
	seen := make(map[string]bool)
	var out []string
	for _, cat := range cats {
		for _, r := range e.indexes.RecipesByCategory[cat] {
			if seen[r] {
				continue
			}
			seen[r] = true
			out = append(out, r)
		}
	}
	sort.Strings(out)
	return out, nil
}

// ListSpoilageChains returns every item prototype that spoils into another item.
func (e *DataEngine) ListSpoilageChains() []SpoilageChain {
	var chains []SpoilageChain
	for _, protoType := range sortedMapKeys(e.raw) {
		for _, itemName := range sortedMapKeys(e.raw[protoType]) {
			proto := e.raw[protoType][itemName]
			spoilResult := getString(proto, "spoil_result")
			ticks, hasTicks := getFloat(proto, "spoil_ticks")
			if spoilResult == "" || !hasTicks {
				continue
			}
			chains = append(chains, SpoilageChain{
				ItemName:    itemName,
				SpoilTicks:  ticks,
				SpoilResult: spoilResult,
			})
		}
	}
	sort.Slice(chains, func(i, j int) bool {
		return chains[i].ItemName < chains[j].ItemName
	})
	return chains
}
