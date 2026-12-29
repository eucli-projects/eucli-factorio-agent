package cli

import (
	"encoding/json"
	"fmt"
	"strings"

	"eucli-factorio-agent/internal/exitcode"
)

func (a *appContext) cmdProto(args []string) error {
	if len(args) == 0 {
		return printSubcommandHelp(a.stdout, "proto")
	}
	first := args[0]
	if first == "-h" || first == "--help" {
		return printSubcommandHelp(a.stdout, "proto")
	}
	sub := strings.ToLower(first)
	rest := args[1:]
	switch sub {
	case "lookup":
		return a.cmdProtoLookup(rest)
	case "recipe":
		return a.cmdProtoRecipe(rest)
	default:
		return exitcode.InvalidArg(fmt.Sprintf("proto 未知子命令 %q（支持 lookup / recipe）", first))
	}
}

type protoLookupFlags struct {
	protoType string
	protoName string
	fields    []string
}

func (f *protoLookupFlags) consume(rest []string, i *int, name, inline string, hasInline bool) (bool, error) {
	switch name {
	case "--type":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.protoType = strings.TrimSpace(v)
		return true, nil
	case "--name":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.protoName = strings.TrimSpace(v)
		return true, nil
	case "--fields":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.fields = parseCSV(v)
		return true, nil
	default:
		return false, nil
	}
}

func (a *appContext) cmdProtoLookup(rest []string) error {
	var src calcDataSourceFlags
	var f protoLookupFlags

	wantHelp, err := a.parseCommonFlagLoop(rest, "proto lookup", func(i *int, name, inline string, hasInline bool) (bool, error) {
		if ok, err := src.consume(rest, i, name, inline, hasInline); ok || err != nil {
			return ok, err
		}
		return f.consume(rest, i, name, inline, hasInline)
	})
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "proto")
	}
	if f.protoType == "" {
		return exitcode.InvalidArg("proto lookup 缺少必填参数 --type")
	}
	if f.protoName == "" {
		return exitcode.InvalidArg("proto lookup 缺少必填参数 --name")
	}

	eng, err := a.loadOfflineCalcEngine(src)
	if err != nil {
		return err
	}
	summary, err := eng.LookupPrototype(f.protoType, f.protoName, f.fields)
	if err != nil {
		return exitcode.NotFoundErr("PROTOTYPE_NOT_FOUND", err.Error())
	}
	if a.jsonMode {
		return a.writeJSON(summary)
	}
	_, _ = fmt.Fprintf(a.stdout, "原型: %s/%s\n", summary.Type, summary.Name)
	if raw, merr := json.Marshal(summary.Fields); merr == nil {
		_, _ = fmt.Fprintln(a.stdout, formatCompactJSON(raw))
	}
	return nil
}

func (a *appContext) cmdProtoRecipe(rest []string) error {
	var src calcDataSourceFlags
	var recipeName string

	wantHelp, err := a.parseCommonFlagLoop(rest, "proto recipe", func(i *int, name, inline string, hasInline bool) (bool, error) {
		if ok, err := src.consume(rest, i, name, inline, hasInline); ok || err != nil {
			return ok, err
		}
		if name == "--name" {
			v, err := consumeFlagValue(rest, i, name, inline, hasInline)
			if err != nil {
				return false, err
			}
			recipeName = strings.TrimSpace(v)
			return true, nil
		}
		return false, nil
	})
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "proto")
	}
	if recipeName == "" {
		return exitcode.InvalidArg("proto recipe 缺少必填参数 --name")
	}

	eng, err := a.loadOfflineCalcEngine(src)
	if err != nil {
		return err
	}
	summary, err := eng.SummarizeRecipe(recipeName)
	if err != nil {
		return exitcode.NotFoundErr("RECIPE_NOT_FOUND", err.Error())
	}
	if a.jsonMode {
		return a.writeJSON(summary)
	}
	_, _ = fmt.Fprintf(a.stdout, "配方: %s  类别: %s  耗时: %.2fs\n", summary.Name, summary.Category, summary.EnergySeconds)
	if len(summary.Machines) > 0 {
		_, _ = fmt.Fprintf(a.stdout, "  可用机器: %s\n", strings.Join(summary.Machines, ", "))
	}
	if len(summary.UnlockedBy) > 0 {
		_, _ = fmt.Fprintf(a.stdout, "  解锁科技: %s\n", strings.Join(summary.UnlockedBy, ", "))
	}
	for _, ing := range summary.Ingredients {
		_, _ = fmt.Fprintf(a.stdout, "  原料: %-24s %.2f (%s)\n", ing.Name, ing.Amount, ing.Type)
	}
	for _, prod := range summary.Products {
		_, _ = fmt.Fprintf(a.stdout, "  产物: %-24s %.2f (%s)\n", prod.Name, prod.Amount, prod.Type)
	}
	return nil
}
