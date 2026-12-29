package calc

import (
	"fmt"
	"math"
	"strings"
)

func lookupRecipeSelection(selections map[string]string, key, name string) string {
	if len(selections) == 0 {
		return ""
	}
	if v := strings.TrimSpace(selections[key]); v != "" {
		return v
	}
	return strings.TrimSpace(selections[name])
}

func (e *DataEngine) resolveProducerNode(
	itemType, name string,
	depth int,
	selections map[string]string,
	pctx *planetContext,
	allowRecycling bool,
) (*chainStructNode, error) {
	key := itemKey(itemType, name)

	// 1. Explicit recipeSelections override always wins.
	if forced := lookupRecipeSelection(selections, key, name); forced != "" {
		return e.resolveForcedProducer(itemType, name, depth, forced, pctx)
	}

	// 2. Planet-viable drill mining.
	allResources := e.indexes.ResourceProducer[key]
	viableResources := filterPlanetResources(allResources, pctx)
	if len(viableResources) > 0 {
		return e.buildMiningStructNode(itemType, name, depth, viableResources[0])
	}

	// 3. Planet-viable offshore tile pumping.
	var pumpTiles []string
	planetPumpable := false
	if itemType == "fluid" {
		pumpTiles = e.indexes.TileFluid[name]
		planetPumpable = len(pumpTiles) > 0 && (pctx == nil || pctx.pumpableFluids[name])
		if planetPumpable {
			return e.buildPumpingStructNode(itemType, name, depth, pumpTiles)
		}
	}

	// 4. Planet-viable normal crafting recipes (excluding recycling and barrel loops).
	genuineRecipes := e.indexes.IngredientProducer[key]
	viableRecipes := filterPlanetRecipes(e.raw, e.indexes, genuineRecipes, pctx)
	if len(viableRecipes) > 0 {
		best := pickBestProducerRecipe(e.raw, viableRecipes, name)
		return e.buildRecipeStructNode(itemType, name, depth, best, pctx)
	}

	// 5. Spoilage conversion (e.g. Gleba iron-bacteria -> iron-ore).
	if spoilSources := e.indexes.SpoilageProducer[key]; len(spoilSources) > 0 {
		return e.buildSpoilStructNode(itemType, name, depth, spoilSources[0]), nil
	}

	// 6. Last-resort recycling when allowRecycling=true (filtering self-referencing X-recycling).
	if allowRecycling {
		if nonSelf := filterNonSelfRecycling(e.raw, e.indexes.RecyclingProducer[key], itemType, name); len(nonSelf) > 0 {
			best := pickBestProducerRecipe(e.raw, nonSelf, name)
			return e.buildRecipeStructNode(itemType, name, depth, best, pctx)
		}
	}

	// 7. Explicit unresolved node with actionable diagnostic note.
	note := diagnoseUnresolved(name, pctx, allResources, pumpTiles, e.indexes.AllNonRecyclingProducer[key], genuineRecipes)
	return &chainStructNode{
		key:              key,
		itemType:         itemType,
		name:             name,
		depth:            depth,
		sourceKind:       "unresolved",
		cycleTimeSeconds: 1,
		outputPerCycle:   1,
		note:             note,
	}, nil
}

func (e *DataEngine) resolveForcedProducer(itemType, name string, depth int, forced string, pctx *planetContext) (*chainStructNode, error) {
	key := itemKey(itemType, name)
	if rawRecipe, ok := e.raw["recipe"][forced]; ok {
		rp := parseRecipeProto(forced, rawRecipe)
		for _, res := range rp.Results {
			if res.Type == itemType && res.Name == name {
				return e.buildRecipeStructNode(itemType, name, depth, forced, pctx)
			}
		}
	}
	for _, src := range e.indexes.SpoilageProducer[key] {
		if src == forced {
			return e.buildSpoilStructNode(itemType, name, depth, forced), nil
		}
	}
	return nil, fmt.Errorf("recipe_selections[%q] = %q does not produce %s", key, forced, key)
}

func (e *DataEngine) buildRecipeStructNode(itemType, name string, depth int, recipeName string, pctx *planetContext) (*chainStructNode, error) {
	rawRecipe, ok := e.raw["recipe"][recipeName]
	if !ok {
		return nil, fmt.Errorf("recipe %q not found", recipeName)
	}
	rp := parseRecipeProto(recipeName, rawRecipe)
	var target *recipeEntry
	for i := range rp.Results {
		if rp.Results[i].Type == itemType && rp.Results[i].Name == name {
			target = &rp.Results[i]
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("recipe %q does not produce %s:%s", recipeName, itemType, name)
	}

	machine, err := pickBestMachine(e.raw, e.indexes, rp.Categories, pctx)
	if err != nil && pctx != nil {
		// Explicit override can target a space-only recipe even when planet is set.
		machine, err = pickBestMachine(e.raw, e.indexes, rp.Categories, nil)
	}
	if err != nil {
		return nil, err
	}

	prod := math.Max(machine.BaseEffect.Productivity, 0)
	outputPerCycle := productivityAdjustedAmount(*target, prod)
	if outputPerCycle <= 0 {
		return nil, fmt.Errorf("recipe %q produces zero expected output for %s", recipeName, name)
	}
	cycleTime := rp.EnergyRequired / machine.CraftingSpeed

	children := make([]chainEdge, 0, len(rp.Ingredients))
	for _, ing := range rp.Ingredients {
		children = append(children, chainEdge{
			key:            itemKey(ing.Type, ing.Name),
			itemType:       ing.Type,
			name:           ing.Name,
			amountPerCycle: ing.Amount,
		})
	}
	kind := "recipe"
	if isRecyclingRecipe(rp) {
		kind = "recycling"
	}
	return &chainStructNode{
		key:              itemKey(itemType, name),
		itemType:         itemType,
		name:             name,
		depth:            depth,
		sourceKind:       kind,
		recipe:           recipeName,
		machine:          machine.Name,
		cycleTimeSeconds: cycleTime,
		outputPerCycle:   outputPerCycle,
		children:         children,
	}, nil
}

func (e *DataEngine) buildMiningStructNode(itemType, name string, depth int, resourceName string) (*chainStructNode, error) {
	res := parseResourceProto(resourceName, e.raw["resource"][resourceName])
	if res.Minable == nil {
		return nil, fmt.Errorf("resource %q is not minable", resourceName)
	}

	drills := e.indexes.ResourceCategory[res.Category]
	if len(drills) == 0 {
		return nil, fmt.Errorf("no mining drill found for resource category %q (resource %q)", res.Category, resourceName)
	}
	var bestName string
	bestSpeed := -1.0
	for _, ref := range drills {
		speed, _ := getFloat(e.raw[ref.Type][ref.Name], "mining_speed")
		if speed <= 0 {
			speed = 1.0
		}
		if speed > bestSpeed || (speed == bestSpeed && ref.Name < bestName) {
			bestSpeed = speed
			bestName = ref.Name
		}
	}

	outputPerCycle := 1.0
	for _, r := range res.Minable.Results {
		if r.Type == itemType && r.Name == name && r.Amount > 0 {
			outputPerCycle = r.Amount
			break
		}
	}
	var children []chainEdge
	if res.Minable.RequiredFluid != "" && res.Minable.FluidAmount > 0 {
		children = append(children, chainEdge{
			key:            itemKey("fluid", res.Minable.RequiredFluid),
			itemType:       "fluid",
			name:           res.Minable.RequiredFluid,
			amountPerCycle: res.Minable.FluidAmount,
		})
	}
	return &chainStructNode{
		key:              itemKey(itemType, name),
		itemType:         itemType,
		name:             name,
		depth:            depth,
		sourceKind:       "mining",
		machine:          bestName,
		cycleTimeSeconds: res.Minable.MiningTime / bestSpeed,
		outputPerCycle:   outputPerCycle,
		children:         children,
	}, nil
}

func (e *DataEngine) buildPumpingStructNode(itemType, name string, depth int, tiles []string) (*chainStructNode, error) {
	pumps := e.indexes.PumpingCandidates
	if len(pumps) == 0 {
		return nil, fmt.Errorf("no fluid pump prototype found to draw %q from tiles [%s]", name, strings.Join(tiles, ", "))
	}
	var bestName string
	bestSpeed := -1.0
	for _, ref := range pumps {
		speed, _ := getFloat(e.raw[ref.Type][ref.Name], "pumping_speed")
		if speed > bestSpeed || (speed == bestSpeed && ref.Name < bestName) {
			bestSpeed = speed
			bestName = ref.Name
		}
	}
	return &chainStructNode{
		key:              itemKey(itemType, name),
		itemType:         itemType,
		name:             name,
		depth:            depth,
		sourceKind:       "pumping",
		machine:          bestName,
		cycleTimeSeconds: 1.0,
		outputPerCycle:   bestSpeed,
	}, nil
}

func (e *DataEngine) buildSpoilStructNode(itemType, name string, depth int, spoilingItem string) *chainStructNode {
	note := fmt.Sprintf("spoils from %s", spoilingItem)
	if ticks, ok := e.lookupSpoilTicks(spoilingItem); ok && ticks > 0 {
		note = fmt.Sprintf("spoils from %s in %.0f ticks", spoilingItem, ticks)
	}
	return &chainStructNode{
		key:              itemKey(itemType, name),
		itemType:         itemType,
		name:             name,
		depth:            depth,
		sourceKind:       "spoil",
		recipe:           spoilingItem,
		cycleTimeSeconds: 1.0,
		outputPerCycle:   1.0,
		note:             note,
		children: []chainEdge{{
			key:            itemKey("item", spoilingItem),
			itemType:       "item",
			name:           spoilingItem,
			amountPerCycle: 1.0,
		}},
	}
}

func (e *DataEngine) lookupSpoilTicks(itemName string) (float64, bool) {
	if item, ok := e.raw["item"][itemName]; ok {
		return getFloat(item, "spoil_ticks")
	}
	for _, bucket := range e.raw {
		if proto, ok := bucket[itemName]; ok {
			if ticks, has := getFloat(proto, "spoil_ticks"); has {
				return ticks, true
			}
		}
	}
	return 0, false
}

func filterPlanetResources(resources []string, pctx *planetContext) []string {
	if pctx == nil {
		return resources
	}
	var out []string
	for _, r := range resources {
		if pctx.resourceNames[r] {
			out = append(out, r)
		}
	}
	return out
}

func filterPlanetRecipes(raw DataRaw, idx *PrototypeIndexes, recipes []string, pctx *planetContext) []string {
	if pctx == nil {
		return recipes
	}
	var out []string
	for _, name := range recipes {
		rp := parseRecipeProto(name, raw["recipe"][name])
		if isRecipePlanetCompatible(idx, rp.Categories, pctx) {
			out = append(out, name)
		}
	}
	return out
}

func filterNonSelfRecycling(raw DataRaw, recipes []string, itemType, name string) []string {
	var out []string
	for _, recipeName := range recipes {
		rp := parseRecipeProto(recipeName, raw["recipe"][recipeName])
		selfRef := false
		for _, ing := range rp.Ingredients {
			if ing.Type == itemType && ing.Name == name {
				selfRef = true
				break
			}
		}
		if !selfRef {
			out = append(out, recipeName)
		}
	}
	return out
}

func scoreProducerRecipe(rp recipeProto, targetName string) int {
	if rp.Name == targetName {
		return 3
	}
	if rp.MainProduct != "" {
		if rp.MainProduct == targetName {
			return 2
		}
		return -1
	}
	if len(rp.Results) <= 1 || rp.Results[0].Name == targetName {
		return 1
	}
	return 0
}

func pickBestProducerRecipe(raw DataRaw, candidates []string, targetName string) string {
	best := candidates[0]
	bestScore := math.MinInt
	for _, name := range candidates {
		score := scoreProducerRecipe(parseRecipeProto(name, raw["recipe"][name]), targetName)
		if score > bestScore || (score == bestScore && name < best) {
			bestScore = score
			best = name
		}
	}
	return best
}

func diagnoseUnresolved(name string, pctx *planetContext, allResources, pumpTiles, allNonRecycling, genuineRecipes []string) string {
	if pctx != nil && len(allResources) > 0 {
		return fmt.Sprintf("%q is minable via [%s], which does not autoplace on %s", name, strings.Join(allResources, ", "), pctx.name)
	}
	if pctx != nil && len(pumpTiles) > 0 {
		return fmt.Sprintf("%q is pumpable from tiles [%s], which do not autoplace on %s", name, strings.Join(pumpTiles, ", "), pctx.name)
	}
	if len(allNonRecycling) > 0 && len(genuineRecipes) == 0 {
		return fmt.Sprintf("%q is only producible via circular barrel-fill/empty logistics [%s]", name, strings.Join(allNonRecycling, ", "))
	}
	if pctx != nil && len(genuineRecipes) > 0 {
		return fmt.Sprintf("%q recipes [%s] require space-platform-only or incompatible surface conditions on %s", name, strings.Join(genuineRecipes, ", "), pctx.name)
	}
	return fmt.Sprintf("no viable producer found for %q", name)
}
