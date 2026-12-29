package calc

import (
	"fmt"
	"sort"
)

// PlanetMinableSummary describes a minable prototype's outputs and fluid requirements.
type PlanetMinableSummary struct {
	MiningTimeSeconds float64    `json:"mining_time_seconds,omitempty"`
	Results           []ItemRate `json:"results"`
	RequiredFluid     string     `json:"required_fluid,omitempty"`
}

// PlanetResourceEntry represents a drill-automatable `resource` prototype autoplaced on a planet.
type PlanetResourceEntry struct {
	Name    string               `json:"name"`
	Minable PlanetMinableSummary `json:"minable"`
}

// PlanetMinableEntity represents a non-resource autoplaced entity (e.g. volcanic rocks) that yields items when hand-mined.
type PlanetMinableEntity struct {
	Name    string               `json:"name"`
	Type    string               `json:"type"`
	Minable PlanetMinableSummary `json:"minable"`
}

// PlanetResources summarizes what is minable and pumpable on a specific planet.
type PlanetResources struct {
	Planet               string                `json:"planet"`
	Resources            []PlanetResourceEntry `json:"resources"`
	OtherMinableEntities []PlanetMinableEntity `json:"other_minable_entities,omitempty"`
	PumpableTileFluids   []string              `json:"pumpable_tile_fluids,omitempty"`
	SurfaceProperties    map[string]float64    `json:"surface_properties,omitempty"`
}

type planetContext struct {
	name              string
	resourceNames     map[string]bool
	pumpableFluids    map[string]bool
	surfaceProperties map[string]float64
}

func buildPlanetAutoplaceIndex(raw DataRaw) map[string]PlanetResources {
	planets := raw["planet"]
	if len(planets) == 0 {
		return make(map[string]PlanetResources)
	}
	protoTypes := sortedMapKeys(raw)
	out := make(map[string]PlanetResources, len(planets))
	for planetName, proto := range planets {
		out[planetName] = computePlanetResources(raw, protoTypes, planetName, proto)
	}
	return out
}

func computePlanetResources(raw DataRaw, sortedProtoTypes []string, planetName string, planet map[string]any) PlanetResources {
	mapGen := getMap(planet, "map_gen_settings")
	autoplace := getMap(mapGen, "autoplace_settings")
	entitySettings := getMap(getMap(autoplace, "entity"), "settings")
	tileSettings := getMap(getMap(autoplace, "tile"), "settings")

	entityNames := sortedAnyMapKeys(entitySettings)
	var resources []PlanetResourceEntry
	var otherEntities []PlanetMinableEntity

	for _, name := range entityNames {
		if resProto, ok := raw["resource"][name]; ok {
			if m := parseMinableProto(getMap(resProto, "minable")); m != nil {
				resources = append(resources, PlanetResourceEntry{
					Name:    name,
					Minable: summarizeMinable(m),
				})
				continue
			}
		}
		if foundType, m := findNonResourceMinable(raw, sortedProtoTypes, name); m != nil {
			otherEntities = append(otherEntities, PlanetMinableEntity{
				Name:    name,
				Type:    foundType,
				Minable: summarizeMinable(m),
			})
		}
	}

	fluidSet := make(map[string]bool)
	for _, tileName := range sortedAnyMapKeys(tileSettings) {
		tileProto := raw["tile"][tileName]
		if tileProto == nil {
			continue
		}
		if fluid := getString(tileProto, "fluid"); fluid != "" {
			fluidSet[fluid] = true
		}
	}
	fluids := make([]string, 0, len(fluidSet))
	for f := range fluidSet {
		fluids = append(fluids, f)
	}
	sort.Strings(fluids)

	surfProps := parseSurfaceProperties(getMap(planet, "surface_properties"))
	return PlanetResources{
		Planet:               planetName,
		Resources:            resources,
		OtherMinableEntities: otherEntities,
		PumpableTileFluids:   fluids,
		SurfaceProperties:    surfProps,
	}
}

func summarizeMinable(m *minableProto) PlanetMinableSummary {
	rates := append([]ItemRate(nil), m.Results...)
	return PlanetMinableSummary{
		MiningTimeSeconds: m.MiningTime,
		Results:           rates,
		RequiredFluid:     m.RequiredFluid,
	}
}

func findNonResourceMinable(raw DataRaw, sortedProtoTypes []string, name string) (string, *minableProto) {
	for _, protoType := range sortedProtoTypes {
		if protoType == "resource" {
			continue
		}
		proto, ok := raw[protoType][name]
		if !ok {
			continue
		}
		if m := parseMinableProto(getMap(proto, "minable")); m != nil {
			return protoType, m
		}
	}
	return "", nil
}

func parseSurfaceProperties(m map[string]any) map[string]float64 {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]float64, len(m))
	for k, v := range m {
		if f, ok := toFloat64(v); ok {
			out[k] = f
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func buildPlanetContext(idx *PrototypeIndexes, planetName string) (*planetContext, error) {
	if planetName == "" {
		return nil, nil
	}
	pr, ok := idx.PlanetAutoplace[planetName]
	if !ok {
		return nil, fmt.Errorf("no planet found named %q", planetName)
	}
	resSet := make(map[string]bool, len(pr.Resources))
	for _, r := range pr.Resources {
		resSet[r.Name] = true
	}
	fluidSet := make(map[string]bool, len(pr.PumpableTileFluids))
	for _, f := range pr.PumpableTileFluids {
		fluidSet[f] = true
	}
	return &planetContext{
		name:              planetName,
		resourceNames:     resSet,
		pumpableFluids:    fluidSet,
		surfaceProperties: pr.SurfaceProperties,
	}, nil
}

// isZeroGravityOnly reports whether a machine pins gravity to [0, 0] (space-platform-only, e.g. crusher).
func isZeroGravityOnly(conds []surfaceCondition) bool {
	for _, c := range conds {
		if c.Property == "gravity" && c.HasMin && c.HasMax && c.Min == 0 && c.Max == 0 {
			return true
		}
	}
	return false
}

func isMachineCompatibleWithPlanet(conds []surfaceCondition, pctx *planetContext) bool {
	if pctx == nil {
		return true
	}
	if isZeroGravityOnly(conds) {
		return false
	}
	for _, c := range conds {
		val, exists := pctx.surfaceProperties[c.Property]
		if !exists {
			continue
		}
		if c.HasMin && val < c.Min {
			return false
		}
		if c.HasMax && val > c.Max {
			return false
		}
	}
	return true
}

func isRecipePlanetCompatible(idx *PrototypeIndexes, categories []string, pctx *planetContext) bool {
	if pctx == nil {
		return true
	}
	candidates := collectCategoryMachines(idx, categories)
	if len(candidates) == 0 {
		return true
	}
	for _, ref := range candidates {
		conds := idx.MachineSurfaceConditions[itemKey(ref.Type, ref.Name)]
		if isMachineCompatibleWithPlanet(conds, pctx) {
			return true
		}
	}
	return false
}

func collectCategoryMachines(idx *PrototypeIndexes, categories []string) []ProtoRef {
	seen := make(map[string]bool)
	var out []ProtoRef
	for _, cat := range categories {
		for _, ref := range idx.CraftingCategory[cat] {
			k := itemKey(ref.Type, ref.Name)
			if seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, ref)
		}
	}
	sortProtoRefs(out)
	return out
}

func sortedMapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedAnyMapKeys(m map[string]any) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
