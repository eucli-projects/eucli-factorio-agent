package cli

import (
	"context"
	"fmt"
	"strings"

	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/protocol"
)

func (a *appContext) cmdPing(args []string) error {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "-") && arg != "-" {
			name, inline, hasInline := splitFlag(arg)
			handled, wantHelp, err := a.consumeServiceFlag(args, &i, name, inline, hasInline)
			if err != nil {
				return err
			}
			if wantHelp {
				return printSubcommandHelp(a.stdout, "ping")
			}
			if handled {
				continue
			}
		}
		return exitcode.InvalidArg(fmt.Sprintf("ping 不支持参数 %q", arg))
	}

	svc, err := a.openService()
	if err != nil {
		return err
	}
	defer func() { _ = svc.Close() }()

	resp, err := svc.Ping(context.Background())
	if err != nil {
		return err
	}
	return a.renderRPCResponse("ping", svc.ServerName(), resp)
}

func (a *appContext) cmdEmergency(args []string) error {
	if len(args) == 0 {
		return printSubcommandHelp(a.stdout, "emergency")
	}
	first := args[0]
	if first == "-h" || first == "--help" {
		return printSubcommandHelp(a.stdout, "emergency")
	}
	sub := strings.ToLower(first)
	rest := args[1:]
	switch sub {
	case "stop":
		return a.cmdEmergencyAction(protocol.ActionEmergStop, "emergency stop", rest)
	case "reset":
		return a.cmdEmergencyAction(protocol.ActionEmergReset, "emergency reset", rest)
	default:
		return exitcode.InvalidArg(fmt.Sprintf("emergency 未知子命令 %q（支持 stop / reset）", first))
	}
}

func (a *appContext) cmdEmergencyAction(action, label string, rest []string) error {
	var reason string
	afterDoubleDash := false
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if !afterDoubleDash && arg == "--" {
			afterDoubleDash = true
			continue
		}
		if afterDoubleDash || !strings.HasPrefix(arg, "-") || arg == "-" {
			return exitcode.InvalidArg(fmt.Sprintf("%s 不支持位置参数 %q", label, arg))
		}
		name, inline, hasInline := splitFlag(arg)
		if name == "--reason" {
			raw, err := consumeFlagValue(rest, &i, name, inline, hasInline)
			if err != nil {
				return err
			}
			reason = raw
			continue
		}
		handled, wantHelp, err := a.consumeServiceFlag(rest, &i, name, inline, hasInline)
		if err != nil {
			return err
		}
		if wantHelp {
			return printSubcommandHelp(a.stdout, "emergency")
		}
		if !handled {
			return exitcode.InvalidArg(fmt.Sprintf("%s 不支持参数 %q", label, arg))
		}
	}

	svc, err := a.openService()
	if err != nil {
		return err
	}
	defer func() { _ = svc.Close() }()

	reqArgs := map[string]any{}
	if strings.TrimSpace(reason) != "" {
		reqArgs["reason"] = reason
	}
	res, err := svc.Submit(context.Background(), protocol.Request{
		RID:    a.rid,
		Action: action,
		Args:   reqArgs,
	}, 0)
	if err != nil {
		return err
	}
	return a.renderSubmitResult(label, res)
}
