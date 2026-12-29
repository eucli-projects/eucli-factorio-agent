package mcp

import (
	"context"
	"fmt"

	"eucli-factorio-agent/internal/calc"
	"eucli-factorio-agent/internal/protocol"
)

func (s *Server) handleCalcProduction(ctx context.Context, args map[string]any) ToolCallResult {
	mode := argString(args, "mode")
	if mode != "ratio" && mode != "chain" {
		return s.errResult(invalidArgRPCError("calc_production 的 mode 必须为 ratio 或 chain"))
	}
	targetPerSec, hasRate, err := argFloat(args, "target_per_sec")
	if err != nil {
		return s.errResult(err)
	}
	if !hasRate || targetPerSec <= 0 {
		return s.errResult(invalidArgRPCError("calc_production 需要 target_per_sec > 0"))
	}
	eng, err := s.loadCalcEngine(ctx)
	if err != nil {
		return s.errResult(err)
	}
	if mode == "ratio" {
		return s.execCalcRatio(eng, args, targetPerSec)
	}
	return s.execCalcChain(eng, args, targetPerSec)
}

func (s *Server) execCalcRatio(eng calc.Engine, args map[string]any, targetPerSec float64) ToolCallResult {
	recipe := argString(args, "recipe")
	if recipe == "" {
		return s.errResult(invalidArgRPCError("calc_production(ratio) 需要非空 recipe"))
	}
	modules, err := argStringSlice(args, "modules")
	if err != nil {
		return s.errResult(err)
	}
	beaconModules, err := argStringSlice(args, "beacon_modules")
	if err != nil {
		return s.errResult(err)
	}
	beaconCount, _, err := argInt(args, "beacon_count")
	if err != nil {
		return s.errResult(err)
	}
	res, err := eng.CalcRatio(calc.RatioRequest{
		Recipe:        recipe,
		TargetProduct: argString(args, "target_product"),
		TargetPerSec:  targetPerSec,
		Machine:       argString(args, "machine"),
		Quality:       argString(args, "quality"),
		Modules:       modules,
		Beacon:        argString(args, "beacon"),
		BeaconCount:   beaconCount,
		BeaconModules: beaconModules,
	})
	if err != nil {
		return s.errResult(calcDomainError(err))
	}
	return s.okResult(res, 0, false)
}

func (s *Server) execCalcChain(eng calc.Engine, args map[string]any, targetPerSec float64) ToolCallResult {
	targetItem := argString(args, "target_item")
	if targetItem == "" {
		return s.errResult(invalidArgRPCError("calc_production(chain) 需要非空 target_item"))
	}
	selections, err := argStringMap(args, "recipe_selections")
	if err != nil {
		return s.errResult(err)
	}
	allowRecycling, _, err := argBool(args, "allow_recycling")
	if err != nil {
		return s.errResult(err)
	}
	maxDepth, _, err := argInt(args, "max_depth")
	if err != nil {
		return s.errResult(err)
	}
	res, err := eng.CalcChain(calc.ChainRequest{
		TargetItem:       targetItem,
		TargetPerSec:     targetPerSec,
		Planet:           argString(args, "planet"),
		RecipeSelections: selections,
		AllowRecycling:   allowRecycling,
		MaxDepth:         maxDepth,
	})
	if err != nil {
		return s.errResult(calcDomainError(err))
	}
	return s.okResult(res, 0, false)
}

func (s *Server) handleProtoQuery(ctx context.Context, args map[string]any) ToolCallResult {
	mode := argString(args, "mode")
	name := argString(args, "name")
	if name == "" {
		return s.errResult(invalidArgRPCError("proto_query 需要非空 name"))
	}
	if mode != "recipe" && mode != "lookup" {
		return s.errResult(invalidArgRPCError("proto_query 的 mode 必须为 recipe 或 lookup"))
	}
	eng, err := s.loadCalcEngine(ctx)
	if err != nil {
		return s.errResult(err)
	}
	if mode == "recipe" {
		res, rerr := eng.SummarizeRecipe(name)
		if rerr != nil {
			return s.errResult(calcDomainError(rerr))
		}
		return s.okResult(res, 0, false)
	}
	protoType := argString(args, "type")
	if protoType == "" {
		return s.errResult(invalidArgRPCError("proto_query(lookup) 需要非空 type"))
	}
	fields, err := argStringSlice(args, "fields")
	if err != nil {
		return s.errResult(err)
	}
	res, lerr := eng.LookupPrototype(protoType, name, fields)
	if lerr != nil {
		return s.errResult(calcDomainError(lerr))
	}
	return s.okResult(res, 0, false)
}

func (s *Server) loadCalcEngine(ctx context.Context) (calc.Engine, error) {
	return s.svc.LoadCalcEngine(ctx, s.dataFile, s.factorioBin, s.modDir, calc.DefaultDumpTimeout)
}

func (s *Server) tryLoadCalcEngine(ctx context.Context) (calc.Engine, error) {
	return s.svc.LoadCalcEngine(ctx, s.dataFile, s.factorioBin, s.modDir, calc.DefaultDumpTimeout)
}

func calcDomainError(err error) error {
	return &protocol.RPCError{
		Code:      protocol.ErrInvalidArgument,
		Message:   fmt.Sprintf("离线算力计算失败: %v", err),
		Effect:    protocol.EffectNotHappened,
		Retriable: false,
	}
}
