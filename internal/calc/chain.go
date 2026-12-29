package calc

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// DefaultMaxDepth caps BFS expansion depth when ChainRequest.MaxDepth is omitted.
const DefaultMaxDepth = 15

type chainEdge struct {
	key            string
	itemType       string
	name           string
	amountPerCycle float64
}

type chainStructNode struct {
	key              string
	itemType         string
	name             string
	depth            int
	sourceKind       string
	recipe           string
	machine          string
	cycleTimeSeconds float64
	outputPerCycle   float64
	note             string
	children         []chainEdge
}

type chainQueueItem struct {
	itemType string
	name     string
	depth    int
}

// CalcChain executes a two-phase planet-aware topological production chain solve:
// Phase 1 discovers the dependency graph via BFS (shared intermediates discovered at shortest depth);
// Phase 2 aggregates demand top-down via Kahn's topological sort, breaking genuine cycles gracefully.
func (e *DataEngine) CalcChain(req ChainRequest) (ChainResult, error) {
	if strings.TrimSpace(req.TargetItem) == "" {
		return ChainResult{}, fmt.Errorf("target_item is required")
	}
	if req.TargetPerSec <= 0 || math.IsNaN(req.TargetPerSec) || math.IsInf(req.TargetPerSec, 0) {
		return ChainResult{}, fmt.Errorf("target_per_sec must be a finite positive number")
	}
	if req.MaxDepth < 0 {
		return ChainResult{}, fmt.Errorf("max_depth must be non-negative")
	}
	maxDepth := req.MaxDepth
	if maxDepth == 0 {
		maxDepth = DefaultMaxDepth
	}

	pctx, err := buildPlanetContext(e.indexes, strings.TrimSpace(req.Planet))
	if err != nil {
		return ChainResult{}, err
	}

	rootType, rootName, pinnedRecipe, err := e.resolveChainRootTarget(strings.TrimSpace(req.TargetItem))
	if err != nil {
		return ChainResult{}, err
	}

	nodes, err := e.discoverChainStructure(rootType, rootName, pinnedRecipe, maxDepth, req.RecipeSelections, pctx, req.AllowRecycling)
	if err != nil {
		return ChainResult{}, err
	}

	rootKey := itemKey(rootType, rootName)
	demand, order, approxSet := propagateChainDemand(rootKey, req.TargetPerSec, nodes)
	return e.buildChainResult(req.Planet, nodes, demand, order, approxSet), nil
}

func (e *DataEngine) resolveChainRootTarget(rawTarget string) (string, string, string, error) {
	if t, n, ok := splitItemKey(rawTarget); ok {
		return t, n, "", nil
	}
	if _, ok := e.raw["fluid"][rawTarget]; ok {
		return "fluid", rawTarget, "", nil
	}
	if e.hasAnyItemOrProducer("item", rawTarget) {
		return "item", rawTarget, "", nil
	}
	if e.hasAnyItemOrProducer("fluid", rawTarget) {
		return "fluid", rawTarget, "", nil
	}
	if rawRecipe, ok := e.raw["recipe"][rawTarget]; ok {
		rp := parseRecipeProto(rawTarget, rawRecipe)
		primary, err := resolveTargetResult(rp.Results, rp, "")
		if err != nil {
			return "", "", "", err
		}
		return primary.Type, primary.Name, rp.Name, nil
	}
	return "", "", "", fmt.Errorf("unknown target item or recipe %q", rawTarget)
}

func (e *DataEngine) hasAnyItemOrProducer(itemType, name string) bool {
	key := itemKey(itemType, name)
	if itemType == "item" {
		if _, ok := e.raw["item"][name]; ok {
			return true
		}
	}
	if len(e.indexes.IngredientProducer[key]) > 0 ||
		len(e.indexes.AllNonRecyclingProducer[key]) > 0 ||
		len(e.indexes.RecyclingProducer[key]) > 0 ||
		len(e.indexes.ResourceProducer[key]) > 0 ||
		len(e.indexes.SpoilageProducer[key]) > 0 {
		return true
	}
	if itemType == "fluid" && len(e.indexes.TileFluid[name]) > 0 {
		return true
	}
	return false
}

func (e *DataEngine) discoverChainStructure(
	rootType, rootName, pinnedRecipe string,
	maxDepth int,
	selections map[string]string,
	pctx *planetContext,
	allowRecycling bool,
) (map[string]*chainStructNode, error) {
	nodes := make(map[string]*chainStructNode)
	rootKey := itemKey(rootType, rootName)
	queued := map[string]bool{rootKey: true}

	var queue []chainQueueItem
	if pinnedRecipe != "" {
		node, err := e.buildRecipeStructNode(rootType, rootName, 0, pinnedRecipe, pctx)
		if err != nil {
			return nil, err
		}
		nodes[rootKey] = node
		queue = enqueueChildren(queue, queued, node.children, 1)
	} else {
		queue = append(queue, chainQueueItem{itemType: rootType, name: rootName, depth: 0})
	}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		key := itemKey(cur.itemType, cur.name)

		if cur.depth > maxDepth {
			nodes[key] = &chainStructNode{
				key:              key,
				itemType:         cur.itemType,
				name:             cur.name,
				depth:            cur.depth,
				sourceKind:       "unresolved",
				cycleTimeSeconds: 1,
				outputPerCycle:   1,
				note:             fmt.Sprintf("max_depth %d reached", maxDepth),
			}
			continue
		}

		node, err := e.resolveProducerNode(cur.itemType, cur.name, cur.depth, selections, pctx, allowRecycling)
		if err != nil {
			return nil, err
		}
		nodes[key] = node
		queue = enqueueChildren(queue, queued, node.children, cur.depth+1)
	}
	return nodes, nil
}

func enqueueChildren(queue []chainQueueItem, queued map[string]bool, children []chainEdge, depth int) []chainQueueItem {
	for _, ch := range children {
		if queued[ch.key] {
			continue
		}
		queued[ch.key] = true
		queue = append(queue, chainQueueItem{itemType: ch.itemType, name: ch.name, depth: depth})
	}
	return queue
}

func propagateChainDemand(rootKey string, targetRate float64, nodes map[string]*chainStructNode) (map[string]float64, []string, map[string]bool) {
	inDegree := make(map[string]int, len(nodes))
	for _, node := range nodes {
		for _, ch := range node.children {
			inDegree[ch.key]++
		}
	}

	demand := map[string]float64{rootKey: targetRate}
	ready := []string{rootKey}
	order := make([]string, 0, len(nodes))
	processed := make(map[string]bool, len(nodes))
	approx := make(map[string]bool)

	for len(order) < len(nodes) {
		if len(ready) == 0 {
			stuck := pickNextUnprocessedKey(nodes, processed)
			if stuck == "" {
				break
			}
			approx[stuck] = true
			ready = append(ready, stuck)
		}
		sortReadyKeys(ready, nodes)
		key := ready[0]
		ready = ready[1:]
		if processed[key] {
			continue
		}
		processed[key] = true
		order = append(order, key)

		node := nodes[key]
		nodeDemand := demand[key]
		cyclesPerSec := 0.0
		if node.outputPerCycle > 0 {
			cyclesPerSec = nodeDemand / node.outputPerCycle
		}
		for _, ch := range node.children {
			demand[ch.key] += cyclesPerSec * ch.amountPerCycle
			inDegree[ch.key]--
			if inDegree[ch.key] <= 0 && !processed[ch.key] {
				ready = append(ready, ch.key)
			}
		}
	}
	return demand, order, approx
}

func sortReadyKeys(keys []string, nodes map[string]*chainStructNode) {
	sort.Slice(keys, func(i, j int) bool {
		ni, nj := nodes[keys[i]], nodes[keys[j]]
		if ni.depth != nj.depth {
			return ni.depth < nj.depth
		}
		return ni.key < nj.key
	})
}

func pickNextUnprocessedKey(nodes map[string]*chainStructNode, processed map[string]bool) string {
	var candidates []string
	for k := range nodes {
		if !processed[k] {
			candidates = append(candidates, k)
		}
	}
	if len(candidates) == 0 {
		return ""
	}
	sortReadyKeys(candidates, nodes)
	return candidates[0]
}

func (e *DataEngine) buildChainResult(planet string, nodes map[string]*chainStructNode, demand map[string]float64, order []string, approxSet map[string]bool) ChainResult {
	outNodes := make([]ChainNode, 0, len(order))
	rawTotals := make(map[string]ItemRate)
	unresolvedSet := make(map[string]bool)
	var warnings []string

	for _, key := range order {
		s := nodes[key]
		nodeDemand := demand[key]
		cyclesPerSec := 0.0
		if s.outputPerCycle > 0 {
			cyclesPerSec = nodeDemand / s.outputPerCycle
		}

		var machinesNeeded float64
		switch s.sourceKind {
		case "recipe", "recycling", "mining", "pumping":
			machinesNeeded = cyclesPerSec * s.cycleTimeSeconds
		}

		var inputs []ItemRate
		for _, ch := range s.children {
			inputs = append(inputs, ItemRate{
				Type:   ch.itemType,
				Name:   ch.name,
				Amount: cyclesPerSec * ch.amountPerCycle,
			})
		}

		note := s.note
		if approxSet[key] {
			cycleNote := "approximate rate due to broken dependency cycle"
			if note == "" {
				note = cycleNote
			} else {
				note = note + "; " + cycleNote
			}
			warnings = append(warnings, fmt.Sprintf("cycle broken at %s; demand is approximate", s.key))
		}

		outNodes = append(outNodes, ChainNode{
			Item:           s.name,
			DemandPerSec:   nodeDemand,
			SourceKind:     s.sourceKind,
			Recipe:         s.recipe,
			Machine:        s.machine,
			MachinesNeeded: machinesNeeded,
			InputsPerSec:   inputs,
			Note:           note,
		})

		if s.sourceKind == "mining" || s.sourceKind == "pumping" {
			prev := rawTotals[s.key]
			prev.Type = s.itemType
			prev.Name = s.name
			prev.Amount += nodeDemand
			rawTotals[s.key] = prev
		}
		if s.sourceKind == "unresolved" {
			unresolvedSet[s.name] = true
		}
	}

	rawInputs := make([]ItemRate, 0, len(rawTotals))
	for _, k := range sortedMapKeys(rawTotals) {
		rawInputs = append(rawInputs, rawTotals[k])
	}
	unresolved := sortedMapKeys(unresolvedSet)
	sort.Strings(warnings)

	return ChainResult{
		Source:      e.Source(),
		Planet:      strings.TrimSpace(planet),
		Approximate: len(approxSet) > 0,
		Nodes:       outNodes,
		RawInputs:   rawInputs,
		Unresolved:  unresolved,
		Warnings:    warnings,
	}
}
