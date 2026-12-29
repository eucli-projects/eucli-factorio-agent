package cli

import (
	"fmt"
	"strings"

	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/ioinput"
	"eucli-factorio-agent/internal/protocol"
)

const validColorHint = "cyan|emerald|amber|magenta|sky|coral|lime|violet 或 R,G,B[,A]"

var validColorPresetNames = map[string]bool{
	"cyan":    true,
	"emerald": true,
	"amber":   true,
	"magenta": true,
	"sky":     true,
	"coral":   true,
	"lime":    true,
	"violet":  true,
}

type actorProfileFlags struct {
	displayName     string
	displayNameSet  bool
	displayNameFile string
	displayNameFSet bool
	clearName       bool
	clearNameSet    bool
	colorRaw        string
	colorSet        bool
	showAITag       bool
	showAITagSet    bool
}

func (f *actorProfileFlags) consume(rest []string, idx *int, name, inline string, hasInline, allowClear bool) (bool, error) {
	switch name {
	case "--display-name":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.displayName, f.displayNameSet = raw, true
		return true, nil
	case "--display-name-file":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.displayNameFile, f.displayNameFSet = raw, true
		return true, nil
	case "--clear-display-name":
		if !allowClear {
			return false, nil
		}
		v, err := parseBoolFlag(name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.clearName, f.clearNameSet = v, true
		return true, nil
	case "--color":
		raw, err := consumeFlagValue(rest, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.colorRaw, f.colorSet = raw, true
		return true, nil
	case "--show-ai-tag":
		v, err := parseBoolFlag(name, inline, hasInline)
		if err != nil {
			return false, err
		}
		f.showAITag, f.showAITagSet = v, true
		return true, nil
	default:
		return false, nil
	}
}

func (f actorProfileFlags) applyTo(args map[string]any, sess *ioinput.Session) error {
	if f.displayNameSet || f.displayNameFSet {
		raw, _, err := sess.ReadTextOption(f.displayNameSet, f.displayName, f.displayNameFSet, f.displayNameFile, "display-name")
		if err != nil {
			return err
		}
		if f.displayNameSet && raw == "" {
			args["display_name"] = ""
		} else {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" {
				return exitcode.InvalidArg("展示名去除空白后不能为空（清空请使用 --clear-display-name 或 --display-name \"\"）")
			}
			args["display_name"] = trimmed
		}
	}

	if f.clearNameSet {
		if f.clearName {
			if dn, ok := args["display_name"].(string); ok && dn != "" {
				return exitcode.InvalidArg("--display-name 与 --clear-display-name 互斥，不能同时设置")
			}
		}
		args["clear_display_name"] = f.clearName
	}

	if f.colorSet {
		parsed, err := parseColorFlag(f.colorRaw)
		if err != nil {
			return err
		}
		args["color"] = parsed
	}

	if f.showAITagSet {
		args["show_ai_tag"] = f.showAITag
	}
	return nil
}

func parseColorFlag(raw string) (any, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, exitcode.InvalidArg("--color 不能为空（支持: " + validColorHint + "）")
	}
	lower := strings.ToLower(trimmed)
	if validColorPresetNames[lower] {
		return lower, nil
	}
	parts := strings.Split(trimmed, ",")
	if len(parts) != 3 && len(parts) != 4 {
		return nil, exitcode.InvalidArg(fmt.Sprintf("非法 --color %q（支持: %s）", raw, validColorHint))
	}
	vals := make([]float64, len(parts))
	for i, part := range parts {
		v, err := parseFiniteFloat(part, "--color")
		if err != nil || v < 0 || v > 255 {
			return nil, exitcode.InvalidArg(fmt.Sprintf("非法 --color 通道值 %q（每个通道必须在 0..255 之间）", strings.TrimSpace(part)))
		}
		vals[i] = v
	}
	out := map[string]any{"r": vals[0], "g": vals[1], "b": vals[2]}
	if len(vals) == 4 {
		out["a"] = vals[3]
	}
	return out, nil
}

func hasProfileMutation(args map[string]any) bool {
	for _, key := range []string{"display_name", "clear_display_name", "color", "show_ai_tag"} {
		if v, ok := args[key]; ok && v != nil {
			return true
		}
	}
	return false
}

func (a *appContext) cmdActorProfile(rest []string) error {
	var f actorProfileFlags
	var rawArgs rawArgsInput

	wantHelp, err := a.parseFlagLoop(rest, "actor profile", &rawArgs, func(i *int, name, inline string, hasInline bool) (bool, error) {
		return f.consume(rest, i, name, inline, hasInline, true)
	})
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "actor")
	}

	sess := ioinput.NewSession(a.stdin)
	args, _, err := rawArgs.load(sess)
	if err != nil {
		return err
	}
	if rawOp, ok := args["op"].(string); ok && strings.TrimSpace(rawOp) != "" && rawOp != "set_profile" {
		return exitcode.InvalidArg(fmt.Sprintf("actor profile 仅支持 op=set_profile，收到 %q", rawOp))
	}
	if err := f.applyTo(args, sess); err != nil {
		return err
	}
	if !hasProfileMutation(args) {
		return exitcode.InvalidArg("actor profile 至少需要提供 --display-name、--display-name-file、--clear-display-name、--color 或 --show-ai-tag 之一")
	}
	args["op"] = "set_profile"
	return a.submitActorAction("actor profile", protocol.ActionActorConfigure, args)
}
