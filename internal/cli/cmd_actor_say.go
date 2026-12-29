package cli

import (
	"fmt"
	"strings"

	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/ioinput"
	"eucli-factorio-agent/internal/protocol"
)

type actorSayFlags struct {
	posMsg         string
	posSet         bool
	msgVal         string
	msgSet         bool
	msgFilePath    string
	msgFileSet     bool
	scope          string
	targetPlayer   string
	bubbleVal      bool
	bubbleSet      bool
	bubbleTicks    int
	bubbleTicksSet bool
}

func (a *appContext) cmdActorSay(rest []string) error {
	var st actorSayFlags
	afterDoubleDash := false
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if !afterDoubleDash && arg == "--" {
			afterDoubleDash = true
			continue
		}
		if !afterDoubleDash && strings.HasPrefix(arg, "-") && arg != "-" {
			wantHelp, err := a.applyActorSayFlag(rest, &i, arg, &st)
			if err != nil {
				return err
			}
			if wantHelp {
				return printSubcommandHelp(a.stdout, "actor")
			}
			continue
		}
		if st.posSet {
			return exitcode.InvalidArg(fmt.Sprintf("actor say 收到多余位置参数 %q", arg))
		}
		st.posMsg = arg
		st.posSet = true
	}

	reqArgs, err := st.buildArgs(ioinput.NewSession(a.stdin))
	if err != nil {
		return err
	}
	return a.submitActorAction("actor say", protocol.ActionActorSay, reqArgs)
}

func (a *appContext) applyActorSayFlag(rest []string, idx *int, arg string, st *actorSayFlags) (bool, error) {
	name, inline, hasInline := splitFlag(arg)
	switch name {
	case "--message":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		st.msgVal, st.msgSet = raw, true
		return false, nil
	case "--message-file":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		st.msgFilePath, st.msgFileSet = raw, true
		return false, nil
	case "--scope":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		st.scope = strings.ToLower(strings.TrimSpace(raw))
		return false, nil
	case "--player":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		st.targetPlayer = strings.TrimSpace(raw)
		return false, nil
	case "--bubble":
		val, err := parseBoolFlag(name, inline, hasInline)
		if err != nil {
			return false, err
		}
		st.bubbleVal, st.bubbleSet = val, true
		return false, nil
	case "--bubble-ticks":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		v, err := parsePosInt(raw, name)
		if err != nil {
			return false, err
		}
		st.bubbleTicks, st.bubbleTicksSet = v, true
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
			return false, exitcode.InvalidArg(fmt.Sprintf("actor say 不支持参数 %q", arg))
		}
		return false, nil
	}
}

func (st actorSayFlags) buildArgs(sess *ioinput.Session) (map[string]any, error) {
	if st.posSet && (st.msgSet || st.msgFileSet) {
		return nil, exitcode.InvalidArg("actor say 的位置消息参数与 --message / --message-file 互斥")
	}

	var message string
	if st.posSet {
		message = st.posMsg
	} else {
		raw, provided, err := sess.ReadTextOption(st.msgSet, st.msgVal, st.msgFileSet, st.msgFilePath, "message")
		if err != nil {
			return nil, err
		}
		if provided {
			message = raw
		}
	}
	message = strings.TrimSpace(message)
	if message == "" {
		return nil, exitcode.InvalidArg("actor say 缺少非空消息内容（支持位置参数、--message 或 --message-file）")
	}

	scope := st.scope
	if scope == "" {
		scope = "force"
	}
	switch scope {
	case "force", "global", "player":
	default:
		return nil, exitcode.InvalidArg(fmt.Sprintf("actor say 非法 --scope %q（支持 force | global | player）", scope))
	}
	if scope == "player" && st.targetPlayer == "" {
		return nil, exitcode.InvalidArg("actor say 当 --scope player 时必须提供 --player <NAME>")
	}

	args := map[string]any{
		"message": message,
		"scope":   scope,
	}
	if st.targetPlayer != "" {
		args["target_player"] = st.targetPlayer
	}
	if st.bubbleSet {
		args["bubble"] = st.bubbleVal
	}
	if st.bubbleTicksSet {
		args["bubble_ticks"] = st.bubbleTicks
	}
	return args, nil
}
