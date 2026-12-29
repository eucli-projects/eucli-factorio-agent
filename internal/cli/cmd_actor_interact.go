package cli

import (
	"fmt"
	"strings"

	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/ioinput"
	"eucli-factorio-agent/internal/protocol"
)

type actorTransferFlags struct {
	pos      posFlags
	op       string
	item     string
	inv      string
	quality  string
	unitNum  int
	unitSet  bool
	count    int
	countSet bool
}

func (f *actorTransferFlags) consume(rest []string, i *int, name, inline string, hasInline bool) (bool, error) {
	if ok, err := f.pos.consume(rest, i, name, inline, hasInline); ok || err != nil {
		return ok, err
	}
	switch name {
	case "--op":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.op = strings.ToLower(strings.TrimSpace(v))
		return true, nil
	case "--unit-number":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		n, err := parsePosInt(v, name)
		if err != nil {
			return false, err
		}
		f.unitNum, f.unitSet = n, true
		return true, nil
	case "--item":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.item = strings.TrimSpace(v)
		return true, nil
	case "--count":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		n, err := parsePosInt(v, name)
		if err != nil {
			return false, err
		}
		f.count, f.countSet = n, true
		return true, nil
	case "--inventory":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.inv = strings.TrimSpace(v)
		return true, nil
	case "--quality":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.quality = strings.TrimSpace(v)
		return true, nil
	default:
		return false, nil
	}
}

func (f *actorTransferFlags) applyTo(args map[string]any) error {
	if err := applyTransferDirection(args, f.op); err != nil {
		return err
	}
	if p, ok, err := f.pos.toMap(); err != nil {
		return err
	} else if ok {
		args["position"] = p
	}
	if f.unitSet {
		args["unit_number"] = f.unitNum
	}
	if f.item != "" {
		args["item"] = f.item
	}
	if f.countSet {
		args["count"] = f.count
	}
	if f.inv != "" {
		args["inventory"] = f.inv
	}
	if f.quality != "" {
		args["quality"] = f.quality
	}
	if d, _ := args["direction"].(string); d != "put" && d != "take" {
		return exitcode.InvalidArg("actor transfer 缺少合法 --op（支持 insert|extract|put|take）")
	}
	if it, _ := args["item"].(string); strings.TrimSpace(it) == "" {
		return exitcode.InvalidArg("actor transfer 缺少必填参数 --item")
	}
	return nil
}

func (a *appContext) cmdActorTransfer(rest []string) error {
	var f actorTransferFlags
	var rawArgs rawArgsInput
	wantHelp, err := a.parseFlagLoop(rest, "actor transfer", &rawArgs, func(i *int, name, inline string, hasInline bool) (bool, error) {
		return f.consume(rest, i, name, inline, hasInline)
	})
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "actor")
	}
	args, _, err := rawArgs.load(ioinput.NewSession(a.stdin))
	if err != nil {
		return err
	}
	if err := f.applyTo(args); err != nil {
		return err
	}
	return a.submitActorAction("actor transfer", protocol.ActionActorTransfer, args)
}

func applyTransferDirection(args map[string]any, op string) error {
	if op != "" {
		dir, err := normalizeTransferOp(op)
		if err != nil {
			return err
		}
		args["direction"] = dir
		return nil
	}
	if _, hasDir := args["direction"]; hasDir {
		return nil
	}
	if rawOp, ok := args["op"].(string); ok && strings.TrimSpace(rawOp) != "" {
		dir, err := normalizeTransferOp(rawOp)
		if err != nil {
			return err
		}
		args["direction"] = dir
	}
	return nil
}

func normalizeTransferOp(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "insert", "put":
		return "put", nil
	case "extract", "take":
		return "take", nil
	default:
		return "", exitcode.InvalidArg(fmt.Sprintf("actor transfer 非法 --op %q（支持 insert | extract）", raw))
	}
}

func (a *appContext) cmdActorConfigure(rest []string) error {
	var rawArgs rawArgsInput
	wantHelp, err := a.parseFlagLoop(rest, "actor configure", &rawArgs, nil)
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "actor")
	}
	args, provided, err := rawArgs.load(ioinput.NewSession(a.stdin))
	if err != nil {
		return err
	}
	if !provided || len(args) == 0 {
		return exitcode.InvalidArg("actor configure 必须通过 --args-file <PATH|-> 或 --args-json <JSON> 提供配置参数")
	}
	return a.submitActorAction("actor configure", protocol.ActionActorConfigure, args)
}

func (a *appContext) cmdActorConstruct(rest []string) error {
	var pos posFlags
	var rawArgs rawArgsInput
	var radius float64
	radiusSet := false

	wantHelp, err := a.parseFlagLoop(rest, "actor construct", &rawArgs, func(i *int, name, inline string, hasInline bool) (bool, error) {
		if ok, err := pos.consume(rest, i, name, inline, hasInline); ok || err != nil {
			return ok, err
		}
		if name == "--radius" {
			v, err := consumeFlagValue(rest, i, name, inline, hasInline)
			if err != nil {
				return false, err
			}
			r, err := parsePosFloat(v, name)
			if err != nil {
				return false, err
			}
			radius, radiusSet = r, true
			return true, nil
		}
		return false, nil
	})
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "actor")
	}
	args, _, err := rawArgs.load(ioinput.NewSession(a.stdin))
	if err != nil {
		return err
	}
	if p, ok, err := pos.toMap(); err != nil {
		return err
	} else if ok {
		args["position"] = p
	}
	if radiusSet {
		args["radius"] = radius
	}
	return a.submitActorAction("actor construct", protocol.ActionActorConstruct, args)
}

func (a *appContext) cmdActorRepair(rest []string) error {
	var pos posFlags
	var rawArgs rawArgsInput
	var unitNum int
	unitSet := false

	wantHelp, err := a.parseFlagLoop(rest, "actor repair", &rawArgs, func(i *int, name, inline string, hasInline bool) (bool, error) {
		if ok, err := pos.consume(rest, i, name, inline, hasInline); ok || err != nil {
			return ok, err
		}
		if name == "--unit-number" {
			v, err := consumeFlagValue(rest, i, name, inline, hasInline)
			if err != nil {
				return false, err
			}
			n, err := parsePosInt(v, name)
			if err != nil {
				return false, err
			}
			unitNum, unitSet = n, true
			return true, nil
		}
		return false, nil
	})
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "actor")
	}
	args, _, err := rawArgs.load(ioinput.NewSession(a.stdin))
	if err != nil {
		return err
	}
	if p, ok, err := pos.toMap(); err != nil {
		return err
	} else if ok {
		args["position"] = p
	}
	if unitSet {
		args["unit_number"] = unitNum
	}
	if _, hasUnit := args["unit_number"]; !hasUnit {
		if _, hasPos := args["position"]; !hasPos {
			return exitcode.InvalidArg("actor repair 必须提供 --unit-number 或 --x/--y")
		}
	}
	return a.submitActorAction("actor repair", protocol.ActionActorRepair, args)
}

func (a *appContext) cmdActorSpaceTravel(rest []string) error {
	var rawArgs rawArgsInput
	var op string

	wantHelp, err := a.parseFlagLoop(rest, "actor space-travel", &rawArgs, func(i *int, name, inline string, hasInline bool) (bool, error) {
		if name == "--op" {
			v, err := consumeFlagValue(rest, i, name, inline, hasInline)
			if err != nil {
				return false, err
			}
			op = strings.ToLower(strings.TrimSpace(v))
			return true, nil
		}
		return false, nil
	})
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "actor")
	}
	args, _, err := rawArgs.load(ioinput.NewSession(a.stdin))
	if err != nil {
		return err
	}
	if op != "" {
		args["op"] = op
	}
	resolvedOp, _ := args["op"].(string)
	switch resolvedOp {
	case "status", "board_rocket", "land_on_planet":
	default:
		return exitcode.InvalidArg(fmt.Sprintf("actor space-travel 必须提供合法 --op（status | board_rocket | land_on_planet），收到 %q", resolvedOp))
	}
	return a.submitActorAction("actor space-travel", protocol.ActionSpaceTravel, args)
}
