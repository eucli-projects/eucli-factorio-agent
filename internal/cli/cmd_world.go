package cli

import (
	"context"
	"fmt"
	"strings"

	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/ioinput"
	"eucli-factorio-agent/internal/protocol"
)

func (a *appContext) cmdWorld(args []string) error {
	if len(args) == 0 {
		return printSubcommandHelp(a.stdout, "world")
	}
	first := args[0]
	if first == "-h" || first == "--help" {
		return printSubcommandHelp(a.stdout, "world")
	}
	sub := strings.ToLower(first)
	rest := args[1:]
	switch sub {
	case "overview":
		return a.cmdWorldOverview(rest)
	case "observe":
		return a.cmdWorldObserve(rest)
	case "inspect":
		return a.cmdWorldInspect(rest)
	case "annotate":
		return a.cmdWorldAnnotate(rest)
	case "snapshot":
		return a.cmdWorldSnapshot(rest)
	default:
		return exitcode.InvalidArg(fmt.Sprintf("world 未知子命令 %q（支持 overview / observe / inspect / annotate / snapshot）", first))
	}
}

func (a *appContext) cmdWorldOverview(rest []string) error {
	var pos posFlags
	var surface string
	var cellSize int
	var radius float64
	cellSet, radiusSet := false, false

	wantHelp, err := a.parseFlagLoop(rest, "world overview", nil, func(i *int, name, inline string, hasInline bool) (bool, error) {
		if ok, err := pos.consume(rest, i, name, inline, hasInline); ok || err != nil {
			return ok, err
		}
		switch name {
		case "--surface":
			v, err := consumeFlagValue(rest, i, name, inline, hasInline)
			if err != nil {
				return false, err
			}
			surface = strings.TrimSpace(v)
			return true, nil
		case "--cell-size":
			v, err := consumeFlagValue(rest, i, name, inline, hasInline)
			if err != nil {
				return false, err
			}
			n, err := parsePosInt(v, name)
			if err != nil {
				return false, err
			}
			cellSize, cellSet = n, true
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
			radius, radiusSet = r, true
			return true, nil
		default:
			return false, nil
		}
	})
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "world")
	}

	reqArgs := map[string]any{}
	if surface != "" {
		reqArgs["surface"] = surface
	}
	if cellSet {
		reqArgs["cell_size"] = cellSize
	}
	if p, ok, err := pos.toMap(); err != nil {
		return err
	} else if ok {
		reqArgs["center"] = p
	}
	if radiusSet {
		reqArgs["radius"] = radius
	}

	svc, err := a.openService()
	if err != nil {
		return err
	}
	defer func() { _ = svc.Close() }()

	resp, err := svc.Read(context.Background(), protocol.ActionWorldOverview, a.resolveActorID(), reqArgs)
	if err != nil {
		return err
	}
	return a.renderRPCResponse("world overview", svc.ServerName(), resp)
}

type worldObserveFlags struct {
	pos         posFlags
	surface     string
	cursor      string
	fields      []string
	types       []string
	names       []string
	radius      float64
	radiusSet   bool
	maxBytes    int
	maxBytesSet bool
}

func (f *worldObserveFlags) consume(rest []string, i *int, name, inline string, hasInline bool) (bool, error) {
	if ok, err := f.pos.consume(rest, i, name, inline, hasInline); ok || err != nil {
		return ok, err
	}
	switch name {
	case "--surface":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.surface = strings.TrimSpace(v)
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
	case "--max-bytes":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		n, err := parsePosInt(v, name)
		if err != nil {
			return false, err
		}
		f.maxBytes, f.maxBytesSet = n, true
		return true, nil
	case "--cursor":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.cursor = strings.TrimSpace(v)
		return true, nil
	case "--fields":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.fields = parseCSV(v)
		return true, nil
	case "--types":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.types = parseCSV(v)
		return true, nil
	case "--names":
		v, err := consumeFlagValue(rest, i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.names = parseCSV(v)
		return true, nil
	default:
		return false, nil
	}
}

func (f *worldObserveFlags) toArgs() (map[string]any, error) {
	reqArgs := map[string]any{}
	if f.surface != "" {
		reqArgs["surface"] = f.surface
	}
	if p, ok, err := f.pos.toMap(); err != nil {
		return nil, err
	} else if ok {
		reqArgs["center"] = p
	}
	if f.radiusSet {
		reqArgs["radius"] = f.radius
	}
	if f.maxBytesSet {
		reqArgs["max_bytes"] = f.maxBytes
	}
	if f.cursor != "" {
		reqArgs["cursor"] = f.cursor
	}
	if len(f.fields) > 0 {
		reqArgs["fields"] = f.fields
	}
	if len(f.types) > 0 {
		reqArgs["types"] = f.types
	}
	if len(f.names) > 0 {
		reqArgs["names"] = f.names
	}
	return reqArgs, nil
}

func (a *appContext) cmdWorldObserve(rest []string) error {
	var f worldObserveFlags
	wantHelp, err := a.parseFlagLoop(rest, "world observe", nil, func(i *int, name, inline string, hasInline bool) (bool, error) {
		return f.consume(rest, i, name, inline, hasInline)
	})
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "world")
	}

	reqArgs, err := f.toArgs()
	if err != nil {
		return err
	}

	svc, err := a.openService()
	if err != nil {
		return err
	}
	defer func() { _ = svc.Close() }()

	resp, err := svc.Read(context.Background(), protocol.ActionWorldObserve, a.resolveActorID(), reqArgs)
	if err != nil {
		return err
	}
	return a.renderRPCResponse("world observe", svc.ServerName(), resp)
}

func (a *appContext) cmdWorldInspect(rest []string) error {
	var pos posFlags
	var surface, entityName string
	var unitNum int
	unitSet := false

	wantHelp, err := a.parseFlagLoop(rest, "world inspect", nil, func(i *int, name, inline string, hasInline bool) (bool, error) {
		if ok, err := pos.consume(rest, i, name, inline, hasInline); ok || err != nil {
			return ok, err
		}
		switch name {
		case "--unit-number":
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
		case "--name":
			v, err := consumeFlagValue(rest, i, name, inline, hasInline)
			if err != nil {
				return false, err
			}
			entityName = strings.TrimSpace(v)
			return true, nil
		case "--surface":
			v, err := consumeFlagValue(rest, i, name, inline, hasInline)
			if err != nil {
				return false, err
			}
			surface = strings.TrimSpace(v)
			return true, nil
		default:
			return false, nil
		}
	})
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "world")
	}

	reqArgs := map[string]any{}
	if surface != "" {
		reqArgs["surface"] = surface
	}
	if unitSet {
		reqArgs["unit_number"] = unitNum
	}
	if p, ok, err := pos.toMap(); err != nil {
		return err
	} else if ok {
		reqArgs["position"] = p
	}
	if entityName != "" {
		reqArgs["name"] = entityName
	}
	if !unitSet {
		if _, hasPos := reqArgs["position"]; !hasPos {
			return exitcode.InvalidArg("world inspect 必须提供 --unit-number 或 --x/--y")
		}
	}

	svc, err := a.openService()
	if err != nil {
		return err
	}
	defer func() { _ = svc.Close() }()

	resp, err := svc.Read(context.Background(), protocol.ActionEntityInspect, a.resolveActorID(), reqArgs)
	if err != nil {
		return err
	}
	return a.renderRPCResponse("world inspect", svc.ServerName(), resp)
}

func (a *appContext) cmdWorldAnnotate(rest []string) error {
	var rawArgs rawArgsInput
	wantHelp, err := a.parseFlagLoop(rest, "world annotate", &rawArgs, nil)
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "world")
	}
	args, provided, err := rawArgs.load(ioinput.NewSession(a.stdin))
	if err != nil {
		return err
	}
	if !provided || len(args) == 0 {
		return exitcode.InvalidArg("world annotate 必须通过 --args-file <PATH|-> 或 --args-json <JSON> 提供标注参数")
	}
	return a.submitActorAction("world annotate", protocol.ActionWorldAnnotate, args)
}
