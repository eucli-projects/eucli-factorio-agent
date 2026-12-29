package cli

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/ioinput"
	"eucli-factorio-agent/internal/protocol"
)

func (a *appContext) submitActorAction(label, action string, reqArgs map[string]any) error {
	svc, err := a.openService()
	if err != nil {
		return err
	}
	defer func() { _ = svc.Close() }()

	res, err := svc.Submit(context.Background(), protocol.Request{
		RID:     a.rid,
		ActorID: a.resolveActorID(),
		Epoch:   a.epoch,
		Action:  action,
		Args:    reqArgs,
	}, a.waitMs)
	if err != nil {
		return err
	}
	return a.renderSubmitResult(label, res)
}

func (a *appContext) cmdActorMove(rest []string) error {
	var pos posFlags
	var rawArgs rawArgsInput
	var radius float64
	radiusSet := false

	wantHelp, err := a.parseFlagLoop(rest, "actor move", &rawArgs, func(i *int, name, inline string, hasInline bool) (bool, error) {
		if ok, err := pos.consume(rest, i, name, inline, hasInline); ok || err != nil {
			return ok, err
		}
		if name == "--radius" {
			val, err := consumeFlagValue(rest, i, name, inline, hasInline)
			if err != nil {
				return false, err
			}
			r, err := parsePosFloat(val, name)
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
	if _, hasPos := args["position"]; !hasPos {
		if _, hasTarget := args["target"]; !hasTarget {
			return exitcode.InvalidArg("actor move 必须提供 --x 与 --y（或在 --args-json/--args-file 中提供 position）")
		}
	}
	return a.submitActorAction("actor move", protocol.ActionActorMove, args)
}

type actorMineFlags struct {
	pos        posFlags
	entityName string
	entityType string
	unitNum    int
	unitSet    bool
	count      int
	countSet   bool
	radius     float64
	radiusSet  bool
}

func (f *actorMineFlags) consume(rest []string, i *int, name, inline string, hasInline bool) (bool, error) {
	if ok, err := f.pos.consume(rest, i, name, inline, hasInline); ok || err != nil {
		return ok, err
	}
	switch name {
	case "--name":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.entityName = strings.TrimSpace(v)
		return true, nil
	case "--type":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.entityType = strings.TrimSpace(v)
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
	case "--radius":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		r, err := parsePosFloat(v, name)
		if err != nil {
			return false, err
		}
		f.radius, f.radiusSet = r, true
		return true, nil
	default:
		return false, nil
	}
}

func (a *appContext) cmdActorMine(rest []string) error {
	var f actorMineFlags
	var rawArgs rawArgsInput
	wantHelp, err := a.parseFlagLoop(rest, "actor mine", &rawArgs, func(i *int, name, inline string, hasInline bool) (bool, error) {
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
	if p, ok, err := f.pos.toMap(); err != nil {
		return err
	} else if ok {
		args["position"] = p
	}
	if f.entityName != "" {
		args["name"] = f.entityName
	}
	if f.entityType != "" {
		args["type"] = f.entityType
	}
	if f.unitSet {
		args["unit_number"] = f.unitNum
	}
	if f.countSet {
		args["count"] = f.count
	}
	if f.radiusSet {
		args["radius"] = f.radius
	}
	return a.submitActorAction("actor mine", protocol.ActionActorMine, args)
}

func (a *appContext) cmdActorCraft(rest []string) error {
	var rawArgs rawArgsInput
	var recipe string
	var count int
	countSet := false

	wantHelp, err := a.parseFlagLoop(rest, "actor craft", &rawArgs, func(i *int, name, inline string, hasInline bool) (bool, error) {
		switch name {
		case "--recipe":
			v, err := consumeFlagValue(rest, i, name, inline, hasInline)
			if err != nil {
				return false, err
			}
			recipe = strings.TrimSpace(v)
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
			count, countSet = n, true
			return true, nil
		default:
			return false, nil
		}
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
	if recipe != "" {
		args["recipe"] = recipe
	}
	if countSet {
		args["count"] = count
	}
	if r, _ := args["recipe"].(string); strings.TrimSpace(r) == "" {
		return exitcode.InvalidArg("actor craft 缺少必填参数 --recipe")
	}
	return a.submitActorAction("actor craft", protocol.ActionActorCraft, args)
}

type actorPlaceFlags struct {
	pos         posFlags
	entityName  string
	dirRaw      string
	mode        string
	quality     string
	count       int
	countSet    bool
	fastReplace bool
	fastSet     bool
}

func (f *actorPlaceFlags) consume(rest []string, i *int, name, inline string, hasInline bool) (bool, error) {
	if ok, err := f.pos.consume(rest, i, name, inline, hasInline); ok || err != nil {
		return ok, err
	}
	switch name {
	case "--name":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.entityName = strings.TrimSpace(v)
		return true, nil
	case "--direction":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.dirRaw = strings.TrimSpace(v)
		return true, nil
	case "--mode":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.mode = strings.ToLower(strings.TrimSpace(v))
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
	case "--fast-replace":
		v, err := parseBoolFlag(name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.fastReplace, f.fastSet = v, true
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

func (f *actorPlaceFlags) applyTo(args map[string]any) error {
	if f.entityName != "" {
		args["name"] = f.entityName
	}
	if p, ok, err := f.pos.toMap(); err != nil {
		return err
	} else if ok {
		args["position"] = p
	}
	if f.dirRaw != "" {
		if n, convErr := strconv.Atoi(f.dirRaw); convErr == nil {
			args["direction"] = n
		} else {
			args["direction"] = strings.ToLower(f.dirRaw)
		}
	}
	if f.mode != "" {
		if f.mode != "single" && f.mode != "line" {
			return exitcode.InvalidArg(fmt.Sprintf("--mode 仅支持 single 或 line，收到 %q", f.mode))
		}
		args["mode"] = f.mode
	}
	if f.countSet {
		args["count"] = f.count
	}
	if f.fastSet {
		args["fast_replace"] = f.fastReplace
	}
	if f.quality != "" {
		args["quality"] = f.quality
	}
	if n, _ := args["name"].(string); strings.TrimSpace(n) == "" {
		return exitcode.InvalidArg("actor place 缺少必填参数 --name")
	}
	if _, hasPos := args["position"]; !hasPos {
		if _, hasFrom := args["from"]; !hasFrom {
			return exitcode.InvalidArg("actor place 必须提供 --x 与 --y（或在 JSON 中提供 position/from）")
		}
	}
	return nil
}

func (a *appContext) cmdActorPlace(rest []string) error {
	var f actorPlaceFlags
	var rawArgs rawArgsInput
	wantHelp, err := a.parseFlagLoop(rest, "actor place", &rawArgs, func(i *int, name, inline string, hasInline bool) (bool, error) {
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
	return a.submitActorAction("actor place", protocol.ActionActorPlace, args)
}
