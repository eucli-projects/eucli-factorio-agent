package calc

type sharedProbability struct {
	Min float64
	Max float64
}

type recipeEntry struct {
	Type                  string
	Name                  string
	Amount                float64
	IgnoredByProductivity float64
	Probability           float64
	HasProbability        bool
	SharedProb            *sharedProbability
}

type recipeProto struct {
	Name                 string
	Category             string
	Categories           []string
	Ingredients          []recipeEntry
	Results              []recipeEntry
	MainProduct          string
	EnergyRequired       float64
	Enabled              bool
	HasEnabled           bool
	Subgroup             string
	AllowProductivity    bool
	HasAllowProductivity bool
	MaxProductivity      float64
	HasMaxProductivity   bool
}

type moduleEffect struct {
	Speed        float64
	Productivity float64
	Consumption  float64
	Pollution    float64
	Quality      float64
}

type surfaceCondition struct {
	Property string
	Min      float64
	Max      float64
	HasMin   bool
	HasMax   bool
}

type machineProto struct {
	Type              string
	Name              string
	CraftingSpeed     float64
	Categories        []string
	ModuleSlots       int
	HasModuleSlots    bool
	AllowedEffects    []string
	HasAllowedEffects bool
	EnergyUsage       string
	BaseEffect        moduleEffect
	UsesBeaconEffects bool
	UsesModuleEffects bool
	SurfaceConditions []surfaceCondition
}

type beaconProto struct {
	Name                       string
	DistributionEffectivity    float64
	HasDistributionEffectivity bool
	Profile                    []float64
	ModuleSlots                int
	HasModuleSlots             bool
	AllowedEffects             []string
	HasAllowedEffects          bool
}

type minableProto struct {
	MiningTime    float64
	Results       []ItemRate
	RequiredFluid string
	FluidAmount   float64
}

type resourceProto struct {
	Name     string
	Category string
	Minable  *minableProto
}

func parseRecipeEntries(arr []any) []recipeEntry {
	if len(arr) == 0 {
		return nil
	}
	out := make([]recipeEntry, 0, len(arr))
	for _, elem := range arr {
		m, ok := elem.(map[string]any)
		if !ok {
			continue
		}
		name := getString(m, "name")
		if name == "" {
			continue
		}
		entryType := getString(m, "type")
		if entryType == "" {
			entryType = "item"
		}
		amount, hasAmount := getFloat(m, "amount")
		if !hasAmount {
			minA, hasMin := getFloat(m, "amount_min")
			maxA, hasMax := getFloat(m, "amount_max")
			if hasMin && hasMax {
				amount = (minA + maxA) / 2.0
			}
		}
		ignored, _ := getFloat(m, "ignored_by_productivity")
		prob, hasProb := getFloat(m, "probability")

		var sp *sharedProbability
		if spMap := getMap(m, "shared_probability"); spMap != nil {
			minV, okMin := getFloat(spMap, "min")
			maxV, okMax := getFloat(spMap, "max")
			if okMin && okMax {
				sp = &sharedProbability{Min: minV, Max: maxV}
			}
		}
		out = append(out, recipeEntry{
			Type:                  entryType,
			Name:                  name,
			Amount:                amount,
			IgnoredByProductivity: ignored,
			Probability:           prob,
			HasProbability:        hasProb,
			SharedProb:            sp,
		})
	}
	return out
}

func parseRecipeProto(name string, m map[string]any) recipeProto {
	cats, hasCats := getStringSlice(m, "categories")
	singleCat := getString(m, "category")
	if !hasCats || len(cats) == 0 {
		if singleCat == "" {
			singleCat = "crafting"
		}
		cats = []string{singleCat}
	} else if singleCat == "" {
		singleCat = cats[0]
	}

	energy, okEnergy := getFloat(m, "energy_required")
	if !okEnergy || energy <= 0 {
		energy = 0.5
	}
	enabled, hasEnabled := getBool(m, "enabled")
	if !hasEnabled {
		enabled = true
	}
	allowProd, hasAllowProd := getBool(m, "allow_productivity")
	maxProd, hasMaxProd := getFloat(m, "maximum_productivity")

	return recipeProto{
		Name:                 name,
		Category:             singleCat,
		Categories:           cats,
		Ingredients:          parseRecipeEntries(getSlice(m, "ingredients")),
		Results:              parseRecipeEntries(getSlice(m, "results")),
		MainProduct:          getString(m, "main_product"),
		EnergyRequired:       energy,
		Enabled:              enabled,
		HasEnabled:           hasEnabled,
		Subgroup:             getString(m, "subgroup"),
		AllowProductivity:    allowProd,
		HasAllowProductivity: hasAllowProd,
		MaxProductivity:      maxProd,
		HasMaxProductivity:   hasMaxProd,
	}
}

func isRecyclingRecipe(rp recipeProto) bool {
	for _, cat := range rp.Categories {
		if cat == "recycling" {
			return true
		}
	}
	return false
}

func isBarrelLogisticsSubgroup(subgroup string) bool {
	return subgroup == "fill-barrel" || subgroup == "empty-barrel"
}

func parseModuleEffect(m map[string]any) moduleEffect {
	if m == nil {
		return moduleEffect{}
	}
	speed, _ := getFloat(m, "speed")
	prod, _ := getFloat(m, "productivity")
	cons, _ := getFloat(m, "consumption")
	poll, _ := getFloat(m, "pollution")
	qual, _ := getFloat(m, "quality")
	return moduleEffect{
		Speed:        speed,
		Productivity: prod,
		Consumption:  cons,
		Pollution:    poll,
		Quality:      qual,
	}
}

func parseSurfaceConditions(m map[string]any) []surfaceCondition {
	arr := getSlice(m, "surface_conditions")
	if len(arr) == 0 {
		return nil
	}
	out := make([]surfaceCondition, 0, len(arr))
	for _, elem := range arr {
		cm, ok := elem.(map[string]any)
		if !ok {
			continue
		}
		prop := getString(cm, "property")
		if prop == "" {
			continue
		}
		minV, hasMin := getFloat(cm, "min")
		maxV, hasMax := getFloat(cm, "max")
		out = append(out, surfaceCondition{
			Property: prop,
			Min:      minV,
			Max:      maxV,
			HasMin:   hasMin,
			HasMax:   hasMax,
		})
	}
	return out
}

func parseMachineProto(protoType, name string, m map[string]any) machineProto {
	speed, okSpeed := getFloat(m, "crafting_speed")
	if !okSpeed || speed <= 0 {
		speed = 1.0
	}
	cats, _ := getStringSlice(m, "crafting_categories")
	slots, hasSlots := getInt(m, "module_slots")
	allowed, hasAllowed := getStringSlice(m, "allowed_effects")

	usesBeacon := true
	usesModule := true
	var baseEffect moduleEffect
	if er := getMap(m, "effect_receiver"); er != nil {
		baseEffect = parseModuleEffect(getMap(er, "base_effect"))
		if b, ok := getBool(er, "uses_beacon_effects"); ok {
			usesBeacon = b
		}
		if b, ok := getBool(er, "uses_module_effects"); ok {
			usesModule = b
		}
	}

	return machineProto{
		Type:              protoType,
		Name:              name,
		CraftingSpeed:     speed,
		Categories:        cats,
		ModuleSlots:       slots,
		HasModuleSlots:    hasSlots,
		AllowedEffects:    allowed,
		HasAllowedEffects: hasAllowed,
		EnergyUsage:       getString(m, "energy_usage"),
		BaseEffect:        baseEffect,
		UsesBeaconEffects: usesBeacon,
		UsesModuleEffects: usesModule,
		SurfaceConditions: parseSurfaceConditions(m),
	}
}

func parseBeaconProto(name string, m map[string]any) beaconProto {
	dist, hasDist := getFloat(m, "distribution_effectivity")
	profile, _ := getFloatSlice(m, "profile")
	slots, hasSlots := getInt(m, "module_slots")
	allowed, hasAllowed := getStringSlice(m, "allowed_effects")
	return beaconProto{
		Name:                       name,
		DistributionEffectivity:    dist,
		HasDistributionEffectivity: hasDist,
		Profile:                    profile,
		ModuleSlots:                slots,
		HasModuleSlots:             hasSlots,
		AllowedEffects:             allowed,
		HasAllowedEffects:          hasAllowed,
	}
}

func parseMinableProto(m map[string]any) *minableProto {
	if m == nil {
		return nil
	}
	miningTime, okTime := getFloat(m, "mining_time")
	if !okTime || miningTime <= 0 {
		miningTime = 1.0
	}

	var results []ItemRate
	if rawResults := getSlice(m, "results"); len(rawResults) > 0 {
		for _, entry := range parseRecipeEntries(rawResults) {
			amt := entry.Amount
			if amt <= 0 {
				amt = 1.0
			}
			results = append(results, ItemRate{
				Type:   entry.Type,
				Name:   entry.Name,
				Amount: amt,
			})
		}
	} else if single := getString(m, "result"); single != "" {
		amt, hasAmt := getFloat(m, "amount")
		if !hasAmt {
			amt, hasAmt = getFloat(m, "count")
		}
		if !hasAmt || amt <= 0 {
			amt = 1.0
		}
		results = append(results, ItemRate{
			Type:   "item",
			Name:   single,
			Amount: amt,
		})
	}

	reqFluid := getString(m, "required_fluid")
	fluidAmt, _ := getFloat(m, "fluid_amount")
	return &minableProto{
		MiningTime:    miningTime,
		Results:       results,
		RequiredFluid: reqFluid,
		FluidAmount:   fluidAmt,
	}
}

func parseResourceProto(name string, m map[string]any) resourceProto {
	cat := getString(m, "category")
	if cat == "" {
		cat = "basic-solid"
	}
	return resourceProto{
		Name:     name,
		Category: cat,
		Minable:  parseMinableProto(getMap(m, "minable")),
	}
}
