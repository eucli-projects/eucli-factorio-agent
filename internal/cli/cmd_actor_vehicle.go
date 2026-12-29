package cli

import (
	"fmt"
	"strings"

	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/ioinput"
	"eucli-factorio-agent/internal/protocol"
)

type actorVehicleFlags struct {
	pos          posFlags
	op           string
	entityName   string
	acceleration string
	steering     string
	unitNum      int
	unitSet      bool
	ticks        int
	ticksSet     bool
}

func (f *actorVehicleFlags) consume(rest []string, i *int, name, inline string, hasInline bool) (bool, error) {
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
	case "--name":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.entityName = strings.TrimSpace(v)
		return true, nil
	case "--acceleration":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.acceleration = strings.ToLower(strings.TrimSpace(v))
		return true, nil
	case "--steering":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.steering = strings.ToLower(strings.TrimSpace(v))
		return true, nil
	case "--ticks":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		n, err := parsePosInt(v, name)
		if err != nil {
			return false, err
		}
		f.ticks, f.ticksSet = n, true
		return true, nil
	default:
		return false, nil
	}
}

func (f *actorVehicleFlags) applyTo(args map[string]any) error {
	if f.op != "" {
		args["op"] = f.op
	}
	resolvedOp, _ := args["op"].(string)
	resolvedOp = strings.ToLower(strings.TrimSpace(resolvedOp))
	switch resolvedOp {
	case "enter", "exit", "drive":
		args["op"] = resolvedOp
	default:
		return exitcode.InvalidArg(fmt.Sprintf("actor vehicle 必须提供合法 --op（enter | exit | drive），收到 %q", resolvedOp))
	}

	if p, ok, err := f.pos.toMap(); err != nil {
		return err
	} else if ok {
		args["position"] = p
	}
	if f.unitSet {
		args["unit_number"] = f.unitNum
	}
	if f.entityName != "" {
		args["name"] = f.entityName
	}
	if f.acceleration != "" {
		if !isValidVehicleAcceleration(f.acceleration) {
			return exitcode.InvalidArg(fmt.Sprintf("actor vehicle 非法 --acceleration %q（支持 accelerating | braking | reversing | nothing）", f.acceleration))
		}
		args["acceleration"] = f.acceleration
	}
	if f.steering != "" {
		if !isValidVehicleSteering(f.steering) {
			return exitcode.InvalidArg(fmt.Sprintf("actor vehicle 非法 --steering %q（支持 straight | left | right）", f.steering))
		}
		args["steering"] = f.steering
	}
	if f.ticksSet {
		args["ticks"] = f.ticks
	}
	return nil
}

func isValidVehicleAcceleration(v string) bool {
	switch v {
	case "accelerating", "braking", "reversing", "nothing":
		return true
	default:
		return false
	}
}

func isValidVehicleSteering(v string) bool {
	switch v {
	case "straight", "left", "right":
		return true
	default:
		return false
	}
}

func (a *appContext) cmdActorVehicle(rest []string) error {
	var f actorVehicleFlags
	var rawArgs rawArgsInput
	wantHelp, err := a.parseFlagLoop(rest, "actor vehicle", &rawArgs, func(i *int, name, inline string, hasInline bool) (bool, error) {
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
	return a.submitActorAction("actor vehicle", protocol.ActionActorVehicle, args)
}
