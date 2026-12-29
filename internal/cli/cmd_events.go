package cli

import (
	"context"
	"fmt"
	"strings"

	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/protocol"
)

func (a *appContext) cmdEvents(args []string) error {
	if len(args) == 0 {
		return printSubcommandHelp(a.stdout, "events")
	}
	first := args[0]
	if first == "-h" || first == "--help" {
		return printSubcommandHelp(a.stdout, "events")
	}
	sub := strings.ToLower(first)
	rest := args[1:]
	switch sub {
	case "summary":
		return a.cmdEventsSummary(rest)
	case "poll":
		return a.cmdEventsPoll(rest)
	default:
		return exitcode.InvalidArg(fmt.Sprintf("events 未知子命令 %q（支持 summary / poll）", first))
	}
}

func (a *appContext) cmdEventsSummary(rest []string) error {
	var cursor int
	cursorSet := false
	wantHelp, err := a.parseFlagLoop(rest, "events summary", nil, func(i *int, name, inline string, hasInline bool) (bool, error) {
		if name == "--cursor" {
			v, err := consumeFlagValue(rest, i, name, inline, hasInline)
			if err != nil {
				return false, err
			}
			n, err := parseNonNegInt(v, name)
			if err != nil {
				return false, err
			}
			cursor, cursorSet = n, true
			return true, nil
		}
		return false, nil
	})
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "events")
	}

	reqArgs := map[string]any{}
	if cursorSet {
		reqArgs["since_seq"] = cursor
	}

	svc, err := a.openService()
	if err != nil {
		return err
	}
	defer func() { _ = svc.Close() }()

	resp, err := svc.Read(context.Background(), protocol.ActionEventsSum, a.resolveActorID(), reqArgs)
	if err != nil {
		return err
	}
	return a.renderRPCResponse("events summary", svc.ServerName(), resp)
}

func (a *appContext) cmdEventsPoll(rest []string) error {
	var cursor, limit int
	var scope string
	cursorSet, limitSet := false, false

	wantHelp, err := a.parseFlagLoop(rest, "events poll", nil, func(i *int, name, inline string, hasInline bool) (bool, error) {
		switch name {
		case "--cursor":
			v, err := consumeFlagValue(rest, i, name, inline, hasInline)
			if err != nil {
				return false, err
			}
			n, err := parseNonNegInt(v, name)
			if err != nil {
				return false, err
			}
			cursor, cursorSet = n, true
			return true, nil
		case "--limit":
			v, err := consumeFlagValue(rest, i, name, inline, hasInline)
			if err != nil {
				return false, err
			}
			n, err := parsePosInt(v, name)
			if err != nil {
				return false, err
			}
			limit, limitSet = n, true
			return true, nil
		case "--scope":
			v, err := consumeFlagValue(rest, i, name, inline, hasInline)
			if err != nil {
				return false, err
			}
			scope = strings.ToLower(strings.TrimSpace(v))
			return true, nil
		default:
			return false, nil
		}
	})
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "events")
	}

	reqArgs := map[string]any{}
	if cursorSet {
		reqArgs["since_seq"] = cursor
	}
	if limitSet {
		reqArgs["limit"] = limit
	}
	if scope != "" {
		switch scope {
		case "both", "global", "actor":
			reqArgs["scope"] = scope
		default:
			return exitcode.InvalidArg(fmt.Sprintf("events poll 非法 --scope %q（支持 both | global | actor）", scope))
		}
	}

	svc, err := a.openService()
	if err != nil {
		return err
	}
	defer func() { _ = svc.Close() }()

	resp, err := svc.Read(context.Background(), protocol.ActionEventsPoll, a.resolveActorID(), reqArgs)
	if err != nil {
		return err
	}
	return a.renderRPCResponse("events poll", svc.ServerName(), resp)
}
