package calc

// SourceInfo discloses where prototype data originated (live Factorio dump vs cached snapshot).
type SourceInfo struct {
	Mode            string   `json:"mode"` // live_dump | cache | static
	FactorioVersion string   `json:"factorio_version"`
	Mods            []string `json:"mods,omitempty"`
}

// PrototypeSummary holds compact metadata about a Factorio 2.1 prototype.
type PrototypeSummary struct {
	Type   string         `json:"type"`
	Name   string         `json:"name"`
	Fields map[string]any `json:"fields,omitempty"`
}

// RecipeSummary provides a token-efficient overview of a Factorio 2.1 recipe.
type RecipeSummary struct {
	Name          string         `json:"name"`
	Category      string         `json:"category"`
	EnergySeconds float64        `json:"energy_seconds"`
	Ingredients   []ItemRate     `json:"ingredients"`
	Products      []ItemRate     `json:"products"`
	Machines      []string       `json:"machines,omitempty"`
	UnlockedBy    []string       `json:"unlocked_by,omitempty"`
	Metadata      map[string]any `json:"metadata,omitempty"`
}

// ItemRate represents an item or fluid rate (amount per cycle or per second).
type ItemRate struct {
	Type   string  `json:"type"` // item | fluid
	Name   string  `json:"name"`
	Amount float64 `json:"amount"`
}

// RatioRequest asks for exact Factorio 2.1 single-recipe machine/rate math.
type RatioRequest struct {
	Recipe        string   `json:"recipe"`
	TargetProduct string   `json:"target_product,omitempty"`
	TargetPerSec  float64  `json:"target_per_sec"`
	Machine       string   `json:"machine,omitempty"`
	Quality       string   `json:"quality,omitempty"`
	Modules       []string `json:"modules,omitempty"`
	Beacon        string   `json:"beacon,omitempty"`
	BeaconCount   int      `json:"beacon_count,omitempty"`
	BeaconModules []string `json:"beacon_modules,omitempty"`
}

// RatioResult reports exact machine count, power, and net per-second flows.
type RatioResult struct {
	Source            SourceInfo `json:"source"`
	Recipe            string     `json:"recipe"`
	Machine           string     `json:"machine"`
	MachinesNeeded    float64    `json:"machines_needed"`
	EffectiveSpeed    float64    `json:"effective_speed"`
	ProductivityBonus float64    `json:"productivity_bonus"`
	PowerKW           float64    `json:"power_kw"`
	InputsPerSec      []ItemRate `json:"inputs_per_sec"`
	OutputsPerSec     []ItemRate `json:"outputs_per_sec"`
	Warnings          []string   `json:"warnings,omitempty"`
}

// ChainRequest asks for a planet-aware full production chain topological solve.
type ChainRequest struct {
	TargetItem       string            `json:"target_item"`
	TargetPerSec     float64           `json:"target_per_sec"`
	Planet           string            `json:"planet,omitempty"`
	RecipeSelections map[string]string `json:"recipe_selections,omitempty"`
	AllowRecycling   bool              `json:"allow_recycling,omitempty"`
	MaxDepth         int               `json:"max_depth,omitempty"`
}

// ChainNode represents one aggregated intermediate/final node in a solved production chain.
type ChainNode struct {
	Item           string     `json:"item"`
	DemandPerSec   float64    `json:"demand_per_sec"`
	SourceKind     string     `json:"source_kind"` // recipe | mining | pumping | spoil | recycling | unresolved
	Recipe         string     `json:"recipe,omitempty"`
	Machine        string     `json:"machine,omitempty"`
	MachinesNeeded float64    `json:"machines_needed,omitempty"`
	InputsPerSec   []ItemRate `json:"inputs_per_sec,omitempty"`
	Note           string     `json:"note,omitempty"`
}

// ChainResult reports the full aggregated production DAG and raw inputs.
type ChainResult struct {
	Source      SourceInfo  `json:"source"`
	Planet      string      `json:"planet,omitempty"`
	Approximate bool        `json:"approximate,omitempty"`
	Nodes       []ChainNode `json:"nodes"`
	RawInputs   []ItemRate  `json:"raw_inputs"`
	Unresolved  []string    `json:"unresolved,omitempty"`
	Warnings    []string    `json:"warnings,omitempty"`
}

// BlueprintSummary describes a decoded Factorio blueprint string (`0` + base64 + zlib).
type BlueprintSummary struct {
	Label        string         `json:"label,omitempty"`
	Version      uint64         `json:"version,omitempty"`
	EntityCount  int            `json:"entity_count"`
	TileCount    int            `json:"tile_count"`
	Width        float64        `json:"width"`
	Height       float64        `json:"height"`
	EntityCounts map[string]int `json:"entity_counts,omitempty"`
	TileCounts   map[string]int `json:"tile_counts,omitempty"`
	SnapToGrid   map[string]int `json:"snap_to_grid,omitempty"`
	Raw          map[string]any `json:"raw,omitempty"`
}

// Engine defines the offline Factorio 2.1 data, production math, and blueprint interface.
type Engine interface {
	Source() SourceInfo
	LookupPrototype(protoType, name string, fields []string) (PrototypeSummary, error)
	SummarizeRecipe(name string) (RecipeSummary, error)
	CalcRatio(req RatioRequest) (RatioResult, error)
	CalcChain(req ChainRequest) (ChainResult, error)
	DecodeBlueprint(bpString string, includeRaw bool) (BlueprintSummary, error)
	EncodeBlueprint(raw map[string]any) (string, error)
}
