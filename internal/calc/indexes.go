package calc

import "sort"

// PrototypeIndexes holds dynamically built, deterministically sorted inverted indexes
// over a Factorio 2.1 + Space Age (and arbitrary mod) data.raw dump.
type PrototypeIndexes struct {
	CraftingCategory         map[string][]ProtoRef
	ResourceCategory         map[string][]ProtoRef
	TileFluid                map[string][]string
	PumpingCandidates        []ProtoRef
	ResourceProducer         map[string][]string
	SpoilageProducer         map[string][]string
	IngredientProducer       map[string][]string // non-recycling, non-barrel
	AllNonRecyclingProducer  map[string][]string // non-recycling (includes barrel for diagnostics/override)
	IngredientConsumer       map[string][]string // non-recycling, non-barrel
	RecyclingProducer        map[string][]string
	RecipeUnlock             map[string][]string
	RecipesByCategory        map[string][]string
	PlanetAutoplace          map[string]PlanetResources
	MachineSurfaceConditions map[string][]surfaceCondition
}

func buildPrototypeIndexes(raw DataRaw) *PrototypeIndexes {
	idx := &PrototypeIndexes{
		CraftingCategory:         buildCategoryIndex(raw, "crafting_categories"),
		ResourceCategory:         buildCategoryIndex(raw, "resource_categories"),
		TileFluid:                buildTileFluidIndex(raw),
		PumpingCandidates:        buildPumpingCandidates(raw),
		ResourceProducer:         buildResourceProducerIndex(raw),
		SpoilageProducer:         buildSpoilageProducerIndex(raw),
		IngredientProducer:       make(map[string][]string),
		AllNonRecyclingProducer:  make(map[string][]string),
		IngredientConsumer:       make(map[string][]string),
		RecyclingProducer:        make(map[string][]string),
		RecipeUnlock:             buildRecipeUnlockIndex(raw),
		RecipesByCategory:        make(map[string][]string),
		PlanetAutoplace:          buildPlanetAutoplaceIndex(raw),
		MachineSurfaceConditions: buildMachineSurfaceConditions(raw),
	}
	populateRecipeIndexes(raw, idx)
	return idx
}

func buildCategoryIndex(raw DataRaw, field string) map[string][]ProtoRef {
	index := make(map[string][]ProtoRef)
	for protoType, bucket := range raw {
		for protoName, proto := range bucket {
			cats, ok := getStringSlice(proto, field)
			if !ok || len(cats) == 0 {
				continue
			}
			ref := ProtoRef{Type: protoType, Name: protoName}
			for _, cat := range cats {
				index[cat] = append(index[cat], ref)
			}
		}
	}
	for cat := range index {
		sortProtoRefs(index[cat])
	}
	return index
}

func buildTileFluidIndex(raw DataRaw) map[string][]string {
	index := make(map[string][]string)
	for tileName, proto := range raw["tile"] {
		fluid := getString(proto, "fluid")
		if fluid == "" {
			continue
		}
		index[fluid] = append(index[fluid], tileName)
	}
	sortStringMapSlices(index)
	return index
}

func buildPumpingCandidates(raw DataRaw) []ProtoRef {
	var candidates []ProtoRef
	for protoType, bucket := range raw {
		for protoName, proto := range bucket {
			speed, ok := getFloat(proto, "pumping_speed")
			if ok && speed > 0 {
				candidates = append(candidates, ProtoRef{Type: protoType, Name: protoName})
			}
		}
	}
	sortProtoRefs(candidates)
	return candidates
}

func buildResourceProducerIndex(raw DataRaw) map[string][]string {
	index := make(map[string][]string)
	for resourceName, proto := range raw["resource"] {
		res := parseResourceProto(resourceName, proto)
		if res.Minable == nil {
			continue
		}
		for _, r := range res.Minable.Results {
			key := itemKey(r.Type, r.Name)
			index[key] = append(index[key], resourceName)
		}
	}
	sortStringMapSlices(index)
	return index
}

func buildSpoilageProducerIndex(raw DataRaw) map[string][]string {
	index := make(map[string][]string)
	for _, bucket := range raw {
		for protoName, proto := range bucket {
			spoilResult := getString(proto, "spoil_result")
			if spoilResult == "" {
				continue
			}
			key := itemKey("item", spoilResult)
			index[key] = append(index[key], protoName)
		}
	}
	sortStringMapSlices(index)
	return index
}

func populateRecipeIndexes(raw DataRaw, idx *PrototypeIndexes) {
	for recipeName, proto := range raw["recipe"] {
		rp := parseRecipeProto(recipeName, proto)
		for _, cat := range rp.Categories {
			idx.RecipesByCategory[cat] = append(idx.RecipesByCategory[cat], recipeName)
		}
		if isRecyclingRecipe(rp) {
			addUniqueRecipeResults(idx.RecyclingProducer, rp, recipeName)
			continue
		}
		addUniqueRecipeResults(idx.AllNonRecyclingProducer, rp, recipeName)
		if isBarrelLogisticsSubgroup(rp.Subgroup) {
			continue
		}
		addUniqueRecipeResults(idx.IngredientProducer, rp, recipeName)
		addUniqueRecipeIngredients(idx.IngredientConsumer, rp, recipeName)
	}
	sortStringMapSlices(idx.RecipesByCategory)
	sortStringMapSlices(idx.RecyclingProducer)
	sortStringMapSlices(idx.AllNonRecyclingProducer)
	sortStringMapSlices(idx.IngredientProducer)
	sortStringMapSlices(idx.IngredientConsumer)
}

func addUniqueRecipeResults(dst map[string][]string, rp recipeProto, recipeName string) {
	seen := make(map[string]bool, len(rp.Results))
	for _, res := range rp.Results {
		key := itemKey(res.Type, res.Name)
		if seen[key] {
			continue
		}
		seen[key] = true
		dst[key] = append(dst[key], recipeName)
	}
}

func addUniqueRecipeIngredients(dst map[string][]string, rp recipeProto, recipeName string) {
	seen := make(map[string]bool, len(rp.Ingredients))
	for _, ing := range rp.Ingredients {
		key := itemKey(ing.Type, ing.Name)
		if seen[key] {
			continue
		}
		seen[key] = true
		dst[key] = append(dst[key], recipeName)
	}
}

func buildRecipeUnlockIndex(raw DataRaw) map[string][]string {
	index := make(map[string][]string)
	for techName, proto := range raw["technology"] {
		effects := getSlice(proto, "effects")
		seen := make(map[string]bool)
		for _, elem := range effects {
			em, ok := elem.(map[string]any)
			if !ok || getString(em, "type") != "unlock-recipe" {
				continue
			}
			recipeName := getString(em, "recipe")
			if recipeName == "" || seen[recipeName] {
				continue
			}
			seen[recipeName] = true
			index[recipeName] = append(index[recipeName], techName)
		}
	}
	sortStringMapSlices(index)
	return index
}

func buildMachineSurfaceConditions(raw DataRaw) map[string][]surfaceCondition {
	index := make(map[string][]surfaceCondition)
	for protoType, bucket := range raw {
		for protoName, proto := range bucket {
			conds := parseSurfaceConditions(proto)
			if len(conds) == 0 {
				continue
			}
			index[itemKey(protoType, protoName)] = conds
		}
	}
	return index
}

func sortProtoRefs(refs []ProtoRef) {
	sort.Slice(refs, func(i, j int) bool {
		if refs[i].Name != refs[j].Name {
			return refs[i].Name < refs[j].Name
		}
		return refs[i].Type < refs[j].Type
	})
}

func sortStringMapSlices(m map[string][]string) {
	for k, vals := range m {
		sort.Strings(vals)
		m[k] = dedupSortedStrings(vals)
	}
}

func dedupSortedStrings(sorted []string) []string {
	if len(sorted) <= 1 {
		return sorted
	}
	out := sorted[:1]
	for _, s := range sorted[1:] {
		if s != out[len(out)-1] {
			out = append(out, s)
		}
	}
	return out
}
