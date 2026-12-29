package cli

import (
	"context"
	"fmt"
	"strings"

	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/ioinput"
	"eucli-factorio-agent/internal/protocol"
)

func (a *appContext) cmdActor(args []string) error {
	if len(args) == 0 {
		return printSubcommandHelp(a.stdout, "actor")
	}
	first := args[0]
	if first == "-h" || first == "--help" {
		return printSubcommandHelp(a.stdout, "actor")
	}
	sub := strings.ToLower(first)
	rest := args[1:]
	switch sub {
	case "list":
		return a.cmdActorList(rest)
	case "claim":
		return a.cmdActorClaim(rest)
	case "release":
		return a.cmdActorRelease(rest)
	case "status":
		return a.cmdActorStatus(rest)
	case "profile":
		return a.cmdActorProfile(rest)
	case "move":
		return a.cmdActorMove(rest)
	case "mine":
		return a.cmdActorMine(rest)
	case "craft":
		return a.cmdActorCraft(rest)
	case "place":
		return a.cmdActorPlace(rest)
	case "transfer":
		return a.cmdActorTransfer(rest)
	case "configure":
		return a.cmdActorConfigure(rest)
	case "construct":
		return a.cmdActorConstruct(rest)
	case "repair":
		return a.cmdActorRepair(rest)
	case "vehicle":
		return a.cmdActorVehicle(rest)
	case "space-travel":
		return a.cmdActorSpaceTravel(rest)
	case "say":
		return a.cmdActorSay(rest)
	default:
		return exitcode.InvalidArg(fmt.Sprintf("actor 未知子命令 %q（使用 efactorio help actor 查看支持列表）", first))
	}
}

func (a *appContext) cmdActorList(rest []string) error {
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if strings.HasPrefix(arg, "-") && arg != "-" {
			name, inline, hasInline := splitFlag(arg)
			handled, wantHelp, err := a.consumeServiceFlag(rest, &i, name, inline, hasInline)
			if err != nil {
				return err
			}
			if wantHelp {
				return printSubcommandHelp(a.stdout, "actor")
			}
			if handled {
				continue
			}
		}
		return exitcode.InvalidArg(fmt.Sprintf("actor list 不支持参数 %q", arg))
	}

	svc, err := a.openService()
	if err != nil {
		return err
	}
	defer func() { _ = svc.Close() }()

	resp, err := svc.Read(context.Background(), protocol.ActionActorList, "", nil)
	if err != nil {
		return err
	}
	return a.renderRPCResponse("actor list", svc.ServerName(), resp)
}

type actorClaimState struct {
	actorID       string
	force         string
	surface       string
	pos           posFlags
	profile       actorProfileFlags
	hbTicks       int
	hbTicksSet    bool
	reflexEnabled bool
	reflexSet     bool
}

func (a *appContext) cmdActorClaim(rest []string) error {
	var st actorClaimState
	afterDoubleDash := false
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if !afterDoubleDash && arg == "--" {
			afterDoubleDash = true
			continue
		}
		if !afterDoubleDash && strings.HasPrefix(arg, "-") && arg != "-" {
			wantHelp, err := a.applyActorClaimFlag(rest, &i, arg, &st)
			if err != nil {
				return err
			}
			if wantHelp {
				return printSubcommandHelp(a.stdout, "actor")
			}
			continue
		}
		if st.actorID != "" {
			return exitcode.InvalidArg(fmt.Sprintf("actor claim 收到多余位置参数 %q", arg))
		}
		st.actorID = strings.TrimSpace(arg)
	}

	if st.actorID == "" {
		st.actorID = a.resolveActorID()
	}
	if st.actorID == "" {
		return exitcode.InvalidArg("actor claim 缺少必填角色标识 <actor_id>")
	}

	reqArgs := map[string]any{}
	if st.force != "" {
		reqArgs["force"] = st.force
	}
	if st.surface != "" {
		reqArgs["surface"] = st.surface
	}
	if pos, ok, err := st.pos.toMap(); err != nil {
		return err
	} else if ok {
		reqArgs["position"] = pos
	}
	if st.hbTicksSet {
		reqArgs["heartbeat_timeout_ticks"] = st.hbTicks
	}
	if st.reflexSet {
		reqArgs["reflex_enabled"] = st.reflexEnabled
	}
	if err := st.profile.applyTo(reqArgs, ioinput.NewSession(a.stdin)); err != nil {
		return err
	}

	svc, err := a.openService()
	if err != nil {
		return err
	}
	defer func() { _ = svc.Close() }()

	resp, err := svc.ClaimActor(context.Background(), st.actorID, reqArgs)
	if err != nil {
		return err
	}
	return a.renderRPCResponse("actor claim", svc.ServerName(), resp)
}

func (a *appContext) applyActorClaimFlag(rest []string, idx *int, arg string, st *actorClaimState) (bool, error) {
	name, inline, hasInline := splitFlag(arg)
	if ok, err := st.pos.consume(rest, idx, name, inline, hasInline); ok || err != nil {
		return false, err
	}
	if ok, err := st.profile.consume(rest, idx, name, inline, hasInline, false); ok || err != nil {
		return false, err
	}
	switch name {
	case "--force":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		st.force = strings.TrimSpace(raw)
		return false, nil
	case "--surface":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		st.surface = strings.TrimSpace(raw)
		return false, nil
	case "--heartbeat-timeout-ticks":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		v, err := parseNonNegInt(raw, name)
		if err != nil {
			return false, err
		}
		st.hbTicks = v
		st.hbTicksSet = true
		return false, nil
	case "--reflex-enabled":
		v, err := parseBoolFlag(name, inline, hasInline)
		if err != nil {
			return false, err
		}
		st.reflexEnabled = v
		st.reflexSet = true
		return false, nil
	default:
		handled, wantHelp, err := a.consumeServiceFlag(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		if wantHelp {
			return true, nil
		}
		if !handled {
			return false, exitcode.InvalidArg(fmt.Sprintf("actor claim 不支持参数 %q", arg))
		}
		return false, nil
	}
}

func (a *appContext) cmdActorRelease(rest []string) error {
	destroy := false
	afterDoubleDash := false
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if !afterDoubleDash && arg == "--" {
			afterDoubleDash = true
			continue
		}
		if afterDoubleDash || !strings.HasPrefix(arg, "-") || arg == "-" {
			return exitcode.InvalidArg(fmt.Sprintf("actor release 不支持位置参数 %q", arg))
		}
		name, inline, hasInline := splitFlag(arg)
		if name == "--destroy" {
			val, err := parseBoolFlag(name, inline, hasInline)
			if err != nil {
				return err
			}
			destroy = val
			continue
		}
		handled, wantHelp, err := a.consumeServiceFlag(rest, &i, name, inline, hasInline)
		if err != nil {
			return err
		}
		if wantHelp {
			return printSubcommandHelp(a.stdout, "actor")
		}
		if !handled {
			return exitcode.InvalidArg(fmt.Sprintf("actor release 不支持参数 %q", arg))
		}
	}

	svc, err := a.openService()
	if err != nil {
		return err
	}
	defer func() { _ = svc.Close() }()

	resp, err := svc.ReleaseActor(context.Background(), a.resolveActorID(), a.epoch, destroy)
	if err != nil {
		return err
	}
	return a.renderRPCResponse("actor release", svc.ServerName(), resp)
}

func (a *appContext) cmdActorStatus(rest []string) error {
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if strings.HasPrefix(arg, "-") && arg != "-" {
			name, inline, hasInline := splitFlag(arg)
			handled, wantHelp, err := a.consumeServiceFlag(rest, &i, name, inline, hasInline)
			if err != nil {
				return err
			}
			if wantHelp {
				return printSubcommandHelp(a.stdout, "actor")
			}
			if handled {
				continue
			}
		}
		return exitcode.InvalidArg(fmt.Sprintf("actor status 不支持参数 %q", arg))
	}

	svc, err := a.openService()
	if err != nil {
		return err
	}
	defer func() { _ = svc.Close() }()

	resp, err := svc.Read(context.Background(), protocol.ActionActorStatus, a.resolveActorID(), nil)
	if err != nil {
		return err
	}
	return a.renderRPCResponse("actor status", svc.ServerName(), resp)
}
