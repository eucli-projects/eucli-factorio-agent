package cli

import (
	"context"
	"fmt"
	"strings"

	"eucli-factorio-agent/internal/calc"
	"eucli-factorio-agent/internal/exitcode"
)

type calcDataSourceFlags struct {
	dataFile    string
	factorioBin string
	modDir      string
}

func (f *calcDataSourceFlags) consume(rest []string, idx *int, name, inline string, hasInline bool) (bool, error) {
	switch name {
	case "--data-file":
		v, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.dataFile = strings.TrimSpace(v)
		return true, nil
	case "--factorio-bin":
		v, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.factorioBin = strings.TrimSpace(v)
		return true, nil
	case "--mod-dir":
		v, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.modDir = strings.TrimSpace(v)
		return true, nil
	default:
		return false, nil
	}
}

func (a *appContext) loadOfflineCalcEngine(src calcDataSourceFlags) (calc.Engine, error) {
	if src.dataFile == "" && src.factorioBin == "" {
		return nil, exitcode.InvalidArg("离线算力必须显式提供 --data-file <JSON> 或 --factorio-bin <PATH>（严禁自动扫描宿主机游戏目录）")
	}
	if src.dataFile != "" && src.factorioBin != "" {
		return nil, exitcode.InvalidArg("--data-file 与 --factorio-bin 不能同时指定")
	}
	svc, err := a.openOfflineService()
	if err != nil {
		return nil, err
	}
	defer func() { _ = svc.Close() }()
	return svc.LoadCalcEngine(context.Background(), src.dataFile, src.factorioBin, src.modDir, 0)
}

func (a *appContext) cmdCalc(args []string) error {
	if len(args) == 0 {
		return printSubcommandHelp(a.stdout, "calc")
	}
	first := args[0]
	if first == "-h" || first == "--help" {
		return printSubcommandHelp(a.stdout, "calc")
	}
	sub := strings.ToLower(first)
	rest := args[1:]
	switch sub {
	case "ratio":
		return a.cmdCalcRatio(rest)
	case "chain":
		return a.cmdCalcChain(rest)
	default:
		return exitcode.InvalidArg(fmt.Sprintf("calc 未知子命令 %q（支持 ratio / chain）", first))
	}
}

func (a *appContext) cmdCalcRatio(rest []string) error {
	var src calcDataSourceFlags
	var req calc.RatioRequest
	rateSet := false

	wantHelp, err := a.parseCommonFlagLoop(rest, "calc ratio", func(i *int, name, inline string, hasInline bool) (bool, error) {
		if ok, err := src.consume(rest, i, name, inline, hasInline); ok || err != nil {
			return ok, err
		}
		return applyCalcRatioFlag(rest, i, name, inline, hasInline, &req, &rateSet)
	})
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "calc")
	}
	if strings.TrimSpace(req.Recipe) == "" {
		return exitcode.InvalidArg("calc ratio 缺少必填参数 --recipe")
	}
	if !rateSet {
		return exitcode.InvalidArg("calc ratio 缺少必填参数 --rate")
	}

	eng, err := a.loadOfflineCalcEngine(src)
	if err != nil {
		return err
	}
	res, err := eng.CalcRatio(req)
	if err != nil {
		return exitcode.InvalidArg(err.Error())
	}
	if a.jsonMode {
		return a.writeJSON(res)
	}
	a.renderCalcRatio(res)
	return nil
}

func (a *appContext) renderCalcRatio(res calc.RatioResult) {
	_, _ = fmt.Fprintf(a.stdout, "配方: %s  机器: %s x %.3f  有效速度: %.3f  产能加成: +%.1f%%  功耗: %.1f kW\n",
		res.Recipe, res.Machine, res.MachinesNeeded, res.EffectiveSpeed, res.ProductivityBonus*100, res.PowerKW)
	for _, in := range res.InputsPerSec {
		_, _ = fmt.Fprintf(a.stdout, "  输入: %-24s %.3f/s (%s)\n", in.Name, in.Amount, in.Type)
	}
	for _, out := range res.OutputsPerSec {
		_, _ = fmt.Fprintf(a.stdout, "  输出: %-24s %.3f/s (%s)\n", out.Name, out.Amount, out.Type)
	}
	for _, w := range res.Warnings {
		_, _ = fmt.Fprintf(a.stdout, "  警告: %s\n", w)
	}
}

func applyCalcRatioFlag(rest []string, idx *int, name, inline string, hasInline bool, req *calc.RatioRequest, rateSet *bool) (bool, error) {
	switch name {
	case "--recipe":
		v, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		req.Recipe = strings.TrimSpace(v)
		return true, nil
	case "--target-product":
		v, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		req.TargetProduct = strings.TrimSpace(v)
		return true, nil
	case "--rate":
		v, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		r, err := parsePosFloat(v, name)
		if err != nil {
			return false, err
		}
		req.TargetPerSec = r
		*rateSet = true
		return true, nil
	case "--machine":
		v, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		req.Machine = strings.TrimSpace(v)
		return true, nil
	case "--quality":
		v, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		req.Quality = strings.TrimSpace(v)
		return true, nil
	case "--modules":
		v, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		req.Modules = parseCSV(v)
		return true, nil
	case "--beacon":
		v, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		req.Beacon = strings.TrimSpace(v)
		return true, nil
	case "--beacon-count":
		v, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		n, err := parseNonNegInt(v, name)
		if err != nil {
			return false, err
		}
		req.BeaconCount = n
		return true, nil
	case "--beacon-modules":
		v, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		req.BeaconModules = parseCSV(v)
		return true, nil
	default:
		return false, nil
	}
}

func applyCalcChainFlag(rest []string, idx *int, name, inline string, hasInline bool, req *calc.ChainRequest, rateSet *bool) (bool, error) {
	switch name {
	case "--target":
		v, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		req.TargetItem = strings.TrimSpace(v)
		return true, nil
	case "--rate":
		v, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		r, err := parsePosFloat(v, name)
		if err != nil {
			return false, err
		}
		req.TargetPerSec = r
		*rateSet = true
		return true, nil
	case "--planet":
		v, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		req.Planet = strings.TrimSpace(v)
		return true, nil
	case "--allow-recycling":
		v, err := parseBoolFlag(name, inline, hasInline)
		if err != nil {
			return false, err
		}
		req.AllowRecycling = v
		return true, nil
	case "--max-depth":
		v, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		n, err := parsePosInt(v, name)
		if err != nil {
			return false, err
		}
		req.MaxDepth = n
		return true, nil
	default:
		return false, nil
	}
}

func (a *appContext) cmdCalcChain(rest []string) error {
	var src calcDataSourceFlags
	var req calc.ChainRequest
	rateSet := false

	wantHelp, err := a.parseCommonFlagLoop(rest, "calc chain", func(i *int, name, inline string, hasInline bool) (bool, error) {
		if ok, err := src.consume(rest, i, name, inline, hasInline); ok || err != nil {
			return ok, err
		}
		return applyCalcChainFlag(rest, i, name, inline, hasInline, &req, &rateSet)
	})
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "calc")
	}
	if strings.TrimSpace(req.TargetItem) == "" {
		return exitcode.InvalidArg("calc chain 缺少必填参数 --target")
	}
	if !rateSet {
		return exitcode.InvalidArg("calc chain 缺少必填参数 --rate")
	}

	eng, err := a.loadOfflineCalcEngine(src)
	if err != nil {
		return err
	}
	res, err := eng.CalcChain(req)
	if err != nil {
		return exitcode.InvalidArg(err.Error())
	}
	if a.jsonMode {
		return a.writeJSON(res)
	}
	a.renderCalcChain(req.TargetItem, res)
	return nil
}

func (a *appContext) renderCalcChain(target string, res calc.ChainResult) {
	_, _ = fmt.Fprintf(a.stdout, "产线求解: 目标=%s 行星=%q 节点数=%d\n", target, res.Planet, len(res.Nodes))
	for _, n := range res.Nodes {
		_, _ = fmt.Fprintf(a.stdout, "  %-24s %.3f/s [%s] recipe=%s machine=%s x %.2f\n",
			n.Item, n.DemandPerSec, n.SourceKind, n.Recipe, n.Machine, n.MachinesNeeded)
	}
	if len(res.RawInputs) > 0 {
		_, _ = fmt.Fprintln(a.stdout, "原料总需求:")
		for _, r := range res.RawInputs {
			_, _ = fmt.Fprintf(a.stdout, "  %-24s %.3f/s (%s)\n", r.Name, r.Amount, r.Type)
		}
	}
}
