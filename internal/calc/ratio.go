package calc

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	// minEffectMultiplier matches Factorio's -80% floor for effective speed and energy consumption.
	minEffectMultiplier = 0.2
	// qualitySpeedPerLevel is Factorio 2.1's crafting speed bonus per quality level (1 + 0.3 * level).
	qualitySpeedPerLevel = 0.3
)

var energyUsageRe = regexp.MustCompile(`^([\d.]+)\s*([kMGT]?)W$`)

// productivityAdjustedAmount computes expected output per craft cycle for one recipe product,
// respecting `ignored_by_productivity` (catalysts/byproducts exempt from productivity bonus)
// and `shared_probability` (`max - min` roll slice width, e.g. scrap-recycling).
func productivityAdjustedAmount(entry recipeEntry, productivityBonus float64) float64 {
	prod := math.Max(productivityBonus, 0)
	exempt := math.Min(math.Max(entry.IgnoredByProductivity, 0), entry.Amount)
	adjusted := (entry.Amount-exempt)*(1.0+prod) + exempt

	if entry.SharedProb != nil {
		width := math.Max(entry.SharedProb.Max-entry.SharedProb.Min, 0)
		return adjusted * width
	}
	if entry.HasProbability {
		return adjusted * math.Max(entry.Probability, 0)
	}
	return adjusted
}

// CalcRatio computes exact Factorio 2.1 single-recipe machine counts, power draw, and net flows.
func (e *DataEngine) CalcRatio(req RatioRequest) (RatioResult, error) {
	if strings.TrimSpace(req.Recipe) == "" {
		return RatioResult{}, fmt.Errorf("recipe name is required")
	}
	if req.TargetPerSec <= 0 || math.IsNaN(req.TargetPerSec) || math.IsInf(req.TargetPerSec, 0) {
		return RatioResult{}, fmt.Errorf("target_per_sec must be a finite positive number")
	}
	if req.BeaconCount < 0 {
		return RatioResult{}, fmt.Errorf("beacon_count must be non-negative")
	}

	rawRecipe, ok := e.raw["recipe"][req.Recipe]
	if !ok {
		return RatioResult{}, fmt.Errorf("no recipe found named %q", req.Recipe)
	}
	rp := parseRecipeProto(req.Recipe, rawRecipe)

	machine, err := e.resolveRatioMachine(rp.Categories, req.Machine)
	if err != nil {
		return RatioResult{}, err
	}
	qualityMult, err := resolveQualitySpeedMultiplier(e.raw, req.Quality)
	if err != nil {
		return RatioResult{}, err
	}
	modEffects, warnings, err := e.validateAndSumMachineModules(machine, rp, req.Modules)
	if err != nil {
		return RatioResult{}, err
	}
	beaconEff, beaconWarns, err := e.computeBeaconEffects(machine, req)
	if err != nil {
		return RatioResult{}, err
	}
	warnings = append(warnings, beaconWarns...)

	totalEff := addModuleEffects(machine.BaseEffect, modEffects, beaconEff)
	prodBonus := math.Max(totalEff.Productivity, 0)
	if rp.HasMaxProductivity && prodBonus > rp.MaxProductivity {
		warnings = append(warnings, fmt.Sprintf("productivity bonus %.2f capped at recipe maximum_productivity %.2f", prodBonus, rp.MaxProductivity))
		prodBonus = rp.MaxProductivity
	}

	effectiveSpeed := machine.CraftingSpeed * qualityMult * math.Max(1.0+totalEff.Speed, minEffectMultiplier)
	cycleTimeSec := rp.EnergyRequired / effectiveSpeed

	primary, err := resolveTargetResult(rp.Results, rp, req.TargetProduct)
	if err != nil {
		return RatioResult{}, err
	}
	outputPerCycle := productivityAdjustedAmount(primary, prodBonus)
	if outputPerCycle <= 0 {
		return RatioResult{}, fmt.Errorf("recipe %q produces zero expected output for %q", rp.Name, primary.Name)
	}

	ratePerMachine := outputPerCycle / cycleTimeSec
	machinesNeeded := req.TargetPerSec / ratePerMachine
	cyclesPerSec := machinesNeeded / cycleTimeSec

	inputs := make([]ItemRate, 0, len(rp.Ingredients))
	for _, ing := range rp.Ingredients {
		inputs = append(inputs, ItemRate{
			Type:   ing.Type,
			Name:   ing.Name,
			Amount: ing.Amount * cyclesPerSec,
		})
	}
	outputs := make([]ItemRate, 0, len(rp.Results))
	for _, res := range rp.Results {
		outputs = append(outputs, ItemRate{
			Type:   res.Type,
			Name:   res.Name,
			Amount: productivityAdjustedAmount(res, prodBonus) * cyclesPerSec,
		})
	}

	var powerKW float64
	if baseKW, ok := parseEnergyUsageKW(machine.EnergyUsage); ok {
		powerKW = baseKW * math.Max(1.0+totalEff.Consumption, minEffectMultiplier) * machinesNeeded
	}

	return RatioResult{
		Source:            e.Source(),
		Recipe:            rp.Name,
		Machine:           machine.Name,
		MachinesNeeded:    machinesNeeded,
		EffectiveSpeed:    effectiveSpeed,
		ProductivityBonus: prodBonus,
		PowerKW:           powerKW,
		InputsPerSec:      inputs,
		OutputsPerSec:     outputs,
		Warnings:          warnings,
	}, nil
}

func (e *DataEngine) resolveRatioMachine(categories []string, explicitName string) (machineProto, error) {
	if strings.TrimSpace(explicitName) == "" {
		return pickBestMachine(e.raw, e.indexes, categories, nil)
	}
	for _, ref := range collectCategoryMachines(e.indexes, categories) {
		if ref.Name == explicitName {
			return parseMachineProto(ref.Type, ref.Name, e.raw[ref.Type][ref.Name]), nil
		}
	}
	return machineProto{}, fmt.Errorf("machine %q cannot craft recipe categories [%s]", explicitName, strings.Join(categories, ", "))
}

func pickBestMachine(raw DataRaw, idx *PrototypeIndexes, categories []string, pctx *planetContext) (machineProto, error) {
	candidates := collectCategoryMachines(idx, categories)
	if len(candidates) == 0 {
		return machineProto{}, fmt.Errorf("no crafting machine found for categories [%s]", strings.Join(categories, ", "))
	}

	var best machineProto
	found := false
	for _, ref := range candidates {
		conds := idx.MachineSurfaceConditions[itemKey(ref.Type, ref.Name)]
		if !isMachineCompatibleWithPlanet(conds, pctx) {
			continue
		}
		m := parseMachineProto(ref.Type, ref.Name, raw[ref.Type][ref.Name])
		if !found || m.CraftingSpeed > best.CraftingSpeed || (m.CraftingSpeed == best.CraftingSpeed && m.Name < best.Name) {
			best = m
			found = true
		}
	}
	if !found {
		return machineProto{}, fmt.Errorf("no planet-compatible crafting machine found for categories [%s]", strings.Join(categories, ", "))
	}
	return best, nil
}

func resolveQualitySpeedMultiplier(raw DataRaw, quality string) (float64, error) {
	q := strings.TrimSpace(quality)
	if q == "" || q == "normal" {
		return 1.0, nil
	}
	proto, ok := raw["quality"][q]
	if !ok {
		return 0, fmt.Errorf("unknown quality tier %q", q)
	}
	if mult, ok := getFloat(proto, "crafting_machine_speed_multiplier"); ok && mult > 0 {
		return mult, nil
	}
	if mult, ok := getFloat(proto, "default_multiplier"); ok && mult > 0 {
		return mult, nil
	}
	level, _ := getFloat(proto, "level")
	return 1.0 + qualitySpeedPerLevel*level, nil
}

func (e *DataEngine) validateAndSumMachineModules(machine machineProto, rp recipeProto, moduleNames []string) (moduleEffect, []string, error) {
	if len(moduleNames) == 0 {
		return moduleEffect{}, nil, nil
	}
	if !machine.UsesModuleEffects {
		return moduleEffect{}, nil, fmt.Errorf("machine %q does not accept module effects", machine.Name)
	}
	if machine.HasModuleSlots && len(moduleNames) > machine.ModuleSlots {
		return moduleEffect{}, nil, fmt.Errorf("machine %q has %d module slot(s); %d requested", machine.Name, machine.ModuleSlots, len(moduleNames))
	}

	var sum moduleEffect
	var warnings []string
	warnedProd := false
	for _, modName := range moduleNames {
		eff, err := lookupModuleEffect(e.raw, modName)
		if err != nil {
			return moduleEffect{}, nil, err
		}
		if err := validateAllowedEffects(machine.AllowedEffects, machine.HasAllowedEffects, modName, eff, fmt.Sprintf("machine %q", machine.Name)); err != nil {
			return moduleEffect{}, nil, err
		}
		if rp.HasAllowProductivity && !rp.AllowProductivity && eff.Productivity > 0 && !warnedProd {
			warnings = append(warnings, fmt.Sprintf("recipe %q marks allow_productivity=false while module %q adds productivity", rp.Name, modName))
			warnedProd = true
		}
		sum = addModuleEffects(sum, eff)
	}
	return sum, warnings, nil
}

func (e *DataEngine) computeBeaconEffects(machine machineProto, req RatioRequest) (moduleEffect, []string, error) {
	if req.BeaconCount == 0 {
		return moduleEffect{}, nil, nil
	}
	if len(req.BeaconModules) == 0 {
		return moduleEffect{}, nil, fmt.Errorf("beacon_modules is required when beacon_count > 0")
	}
	if !machine.UsesBeaconEffects {
		return moduleEffect{}, []string{fmt.Sprintf("machine %q ignores beacon effects", machine.Name)}, nil
	}

	beacon, err := resolveBeaconProto(e.raw, req.Beacon)
	if err != nil {
		return moduleEffect{}, nil, err
	}
	if !beacon.HasDistributionEffectivity || len(beacon.Profile) == 0 {
		return moduleEffect{}, nil, fmt.Errorf("beacon %q lacks distribution_effectivity or profile array", beacon.Name)
	}
	if beacon.HasModuleSlots && len(req.BeaconModules) > beacon.ModuleSlots {
		return moduleEffect{}, nil, fmt.Errorf("beacon %q has %d module slot(s); %d requested", beacon.Name, beacon.ModuleSlots, len(req.BeaconModules))
	}

	var perBeacon moduleEffect
	for _, modName := range req.BeaconModules {
		eff, err := lookupModuleEffect(e.raw, modName)
		if err != nil {
			return moduleEffect{}, nil, err
		}
		if err := validateAllowedEffects(beacon.AllowedEffects, beacon.HasAllowedEffects, modName, eff, fmt.Sprintf("beacon %q", beacon.Name)); err != nil {
			return moduleEffect{}, nil, err
		}
		if err := validateAllowedEffects(machine.AllowedEffects, machine.HasAllowedEffects, modName, eff, fmt.Sprintf("machine %q", machine.Name)); err != nil {
			return moduleEffect{}, nil, err
		}
		perBeacon = addModuleEffects(perBeacon, eff)
	}

	idx := req.BeaconCount
	if idx > len(beacon.Profile) {
		idx = len(beacon.Profile)
	}
	transmission := beacon.DistributionEffectivity * float64(req.BeaconCount) * beacon.Profile[idx-1]
	return scaleModuleEffect(perBeacon, transmission), nil, nil
}

func resolveBeaconProto(raw DataRaw, explicitName string) (beaconProto, error) {
	beacons := raw["beacon"]
	if len(beacons) == 0 {
		return beaconProto{}, fmt.Errorf("no beacon prototypes found in data.raw")
	}
	name := strings.TrimSpace(explicitName)
	if name == "" {
		if _, ok := beacons["beacon"]; ok {
			name = "beacon"
		} else {
			name = sortedMapKeys(beacons)[0]
		}
	}
	proto, ok := beacons[name]
	if !ok {
		return beaconProto{}, fmt.Errorf("no beacon prototype found named %q", name)
	}
	return parseBeaconProto(name, proto), nil
}

func lookupModuleEffect(raw DataRaw, modName string) (moduleEffect, error) {
	proto, ok := raw["module"][modName]
	if !ok {
		return moduleEffect{}, fmt.Errorf("no module found named %q", modName)
	}
	return parseModuleEffect(getMap(proto, "effect")), nil
}

// validateAllowedEffects enforces Factorio's EffectTypeLimitation rule:
// only beneficial effects (positive speed/productivity/quality, negative consumption/pollution)
// must be listed in `allowed_effects`.
func validateAllowedEffects(allowed []string, hasAllowed bool, modName string, eff moduleEffect, holderLabel string) error {
	if !hasAllowed {
		return nil
	}
	checks := []struct {
		name       string
		beneficial bool
	}{
		{"speed", eff.Speed > 0},
		{"productivity", eff.Productivity > 0},
		{"quality", eff.Quality > 0},
		{"consumption", eff.Consumption < 0},
		{"pollution", eff.Pollution < 0},
	}
	for _, c := range checks {
		if c.beneficial && !slices.Contains(allowed, c.name) {
			return fmt.Errorf("%s does not allow the %q effect used by module %q", holderLabel, c.name, modName)
		}
	}
	return nil
}

func resolveTargetResult(results []recipeEntry, rp recipeProto, explicitTarget string) (recipeEntry, error) {
	if len(results) == 0 {
		return recipeEntry{}, fmt.Errorf("recipe %q has no results to target", rp.Name)
	}
	if explicitTarget != "" {
		for _, r := range results {
			if r.Name == explicitTarget {
				return r, nil
			}
		}
		return recipeEntry{}, fmt.Errorf("recipe %q has no result named %q", rp.Name, explicitTarget)
	}
	if rp.MainProduct != "" {
		for _, r := range results {
			if r.Name == rp.MainProduct {
				return r, nil
			}
		}
	}
	for _, r := range results {
		if r.Name == rp.Name {
			return r, nil
		}
	}
	return results[0], nil
}

func parseEnergyUsageKW(raw string) (float64, bool) {
	m := energyUsageRe.FindStringSubmatch(strings.TrimSpace(raw))
	if len(m) != 3 {
		return 0, false
	}
	val, err := strconv.ParseFloat(m[1], 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) {
		return 0, false
	}
	switch m[2] {
	case "":
		return val * 1e-3, true
	case "k":
		return val, true
	case "M":
		return val * 1e3, true
	case "G":
		return val * 1e6, true
	case "T":
		return val * 1e9, true
	default:
		return 0, false
	}
}

func addModuleEffects(effects ...moduleEffect) moduleEffect {
	var total moduleEffect
	for _, e := range effects {
		total.Speed += e.Speed
		total.Productivity += e.Productivity
		total.Consumption += e.Consumption
		total.Pollution += e.Pollution
		total.Quality += e.Quality
	}
	return total
}

func scaleModuleEffect(eff moduleEffect, factor float64) moduleEffect {
	return moduleEffect{
		Speed:        eff.Speed * factor,
		Productivity: eff.Productivity * factor,
		Consumption:  eff.Consumption * factor,
		Pollution:    eff.Pollution * factor,
		Quality:      eff.Quality * factor,
	}
}
