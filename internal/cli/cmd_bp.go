package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"eucli-factorio-agent/internal/calc"
	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/ioinput"
	"eucli-factorio-agent/internal/protocol"
)

var allowedBlueprintPlanOps = map[string]bool{
	"place_ghosts":        true,
	"remove_ghosts":       true,
	"mark_deconstruction": true,
	"get_occupancy":       true,
	"trace_belt":          true,
	"check_train_stop":    true,
	"find_buildable":      true,
}

var readOnlyBlueprintPlanOps = map[string]bool{
	"get_occupancy":    true,
	"trace_belt":       true,
	"check_train_stop": true,
	"find_buildable":   true,
}

func (a *appContext) cmdBP(args []string) error {
	if len(args) == 0 {
		return printSubcommandHelp(a.stdout, "bp")
	}
	first := args[0]
	if first == "-h" || first == "--help" {
		return printSubcommandHelp(a.stdout, "bp")
	}
	sub := strings.ToLower(first)
	rest := args[1:]
	switch sub {
	case "inspect":
		return a.cmdBPInspect(rest)
	case "plan":
		return a.cmdBPPlan(rest)
	default:
		return exitcode.InvalidArg(fmt.Sprintf("bp 未知子命令 %q（支持 inspect / plan）", first))
	}
}

type bpInspectFlags struct {
	strSet     bool
	strVal     string
	fileSet    bool
	filePath   string
	includeRaw bool
	dataFile   string
}

func (f *bpInspectFlags) consume(rest []string, i *int, name, inline string, hasInline bool) (bool, error) {
	switch name {
	case "--string":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.strSet, f.strVal = true, v
		return true, nil
	case "--string-file":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.fileSet, f.filePath = true, v
		return true, nil
	case "--raw":
		v, err := parseBoolFlag(name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.includeRaw = v
		return true, nil
	case "--data-file":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.dataFile = strings.TrimSpace(v)
		return true, nil
	default:
		return false, nil
	}
}

func (a *appContext) cmdBPInspect(rest []string) error {
	var f bpInspectFlags
	wantHelp, err := a.parseCommonFlagLoop(rest, "bp inspect", func(i *int, name, inline string, hasInline bool) (bool, error) {
		return f.consume(rest, i, name, inline, hasInline)
	})
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "bp")
	}

	bpText, provided, err := ioinput.NewSession(a.stdin).ReadTextOption(f.strSet, f.strVal, f.fileSet, f.filePath, "string")
	if err != nil {
		return err
	}
	if !provided || strings.TrimSpace(bpText) == "" {
		return exitcode.InvalidArg("bp inspect 必须通过 --string <BP> 或 --string-file <PATH|-> 提供蓝图字符串")
	}

	summary, err := decodeBlueprintOffline(bpText, f.dataFile, f.includeRaw)
	if err != nil {
		return err
	}
	if a.jsonMode {
		return a.writeJSON(summary)
	}
	a.renderBlueprintSummary(summary, f.includeRaw)
	return nil
}

func decodeBlueprintOffline(bpText, dataFile string, includeRaw bool) (calc.BlueprintSummary, error) {
	if dataFile != "" {
		eng, loadErr := calc.LoadFromFile(dataFile, calc.SourceInfo{Mode: "static"})
		if loadErr != nil {
			return calc.BlueprintSummary{}, exitcode.SourceErr("CALC_LOAD_FAILED", loadErr.Error(), loadErr)
		}
		summary, err := eng.DecodeBlueprint(bpText, includeRaw)
		if err != nil {
			return calc.BlueprintSummary{}, exitcode.InvalidArg(fmt.Sprintf("蓝图解码失败: %v", err))
		}
		return summary, nil
	}
	summary, err := calc.DecodeBlueprint(bpText, includeRaw)
	if err != nil {
		return calc.BlueprintSummary{}, exitcode.InvalidArg(fmt.Sprintf("蓝图解码失败: %v", err))
	}
	return summary, nil
}

func (a *appContext) renderBlueprintSummary(summary calc.BlueprintSummary, includeRaw bool) {
	_, _ = fmt.Fprintf(a.stdout, "蓝图标签: %q  版本: %d\n", summary.Label, summary.Version)
	_, _ = fmt.Fprintf(a.stdout, "尺寸: %.2f x %.2f  实体数: %d  地砖数: %d\n",
		summary.Width, summary.Height, summary.EntityCount, summary.TileCount)
	if len(summary.EntityCounts) > 0 {
		names := make([]string, 0, len(summary.EntityCounts))
		for k := range summary.EntityCounts {
			names = append(names, k)
		}
		sort.Strings(names)
		_, _ = fmt.Fprintln(a.stdout, "实体清单:")
		for _, n := range names {
			_, _ = fmt.Fprintf(a.stdout, "  %-32s %d\n", n, summary.EntityCounts[n])
		}
	}
	if includeRaw && len(summary.Raw) > 0 {
		if raw, merr := json.Marshal(summary.Raw); merr == nil {
			_, _ = fmt.Fprintln(a.stdout, formatCompactJSON(raw))
		}
	}
}

func (a *appContext) cmdBPPlan(rest []string) error {
	var rawArgs rawArgsInput
	var op string
	var dryRun bool
	dryRunSet := false

	wantHelp, err := a.parseFlagLoop(rest, "bp plan", &rawArgs, func(i *int, name, inline string, hasInline bool) (bool, error) {
		switch name {
		case "--op":
			v, err := consumeFlagValue(rest, i, name, inline, hasInline)
			if err != nil {
				return false, err
			}
			op = strings.ToLower(strings.TrimSpace(v))
			return true, nil
		case "--dry-run":
			v, err := parseBoolFlag(name, inline, hasInline)
			if err != nil {
				return false, err
			}
			dryRun, dryRunSet = v, true
			return true, nil
		default:
			return false, nil
		}
	})
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "bp")
	}

	args, provided, err := rawArgs.load(ioinput.NewSession(a.stdin))
	if err != nil {
		return err
	}
	if !provided {
		return exitcode.InvalidArg("bp plan 必须通过 --args-file <PATH|-> 或 --args-json <JSON> 提供规划参数")
	}
	if op != "" {
		args["op"] = op
	}
	resolvedOp, _ := args["op"].(string)
	if !allowedBlueprintPlanOps[resolvedOp] {
		return exitcode.InvalidArg(fmt.Sprintf("bp plan 缺少合法 --op %q（支持 place_ghosts|remove_ghosts|mark_deconstruction|get_occupancy|trace_belt|check_train_stop|find_buildable）", resolvedOp))
	}
	if dryRunSet {
		args["dry_run"] = dryRun
	}

	isDry, _ := args["dry_run"].(bool)
	if readOnlyBlueprintPlanOps[resolvedOp] || isDry {
		svc, err := a.openService()
		if err != nil {
			return err
		}
		defer func() { _ = svc.Close() }()

		resp, err := svc.Read(context.Background(), protocol.ActionBlueprintPlan, a.resolveActorID(), args)
		if err != nil {
			return err
		}
		return a.renderRPCResponse("bp plan", svc.ServerName(), resp)
	}
	return a.submitActorAction("bp plan", protocol.ActionBlueprintPlan, args)
}
