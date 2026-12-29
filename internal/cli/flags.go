package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/ioinput"
	"eucli-factorio-agent/internal/protocol"
	"eucli-factorio-agent/internal/service"
)

type rawArgsInput struct {
	jsonSet  bool
	jsonVal  string
	fileSet  bool
	filePath string
}

type posFlags struct {
	xSet bool
	xVal float64
	ySet bool
	yVal float64
}

type rpcOutput struct {
	Server string          `json:"server,omitempty"`
	RID    string          `json:"rid,omitempty"`
	Tick   uint64          `json:"tick,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
}

func splitFlag(raw string) (string, string, bool) {
	if strings.HasPrefix(raw, "--") {
		if k, v, ok := strings.Cut(raw, "="); ok {
			return k, v, true
		}
	}
	return raw, "", false
}

func consumeFlagValue(args []string, idx *int, name, inline string, hasInline bool) (string, error) {
	if hasInline {
		return inline, nil
	}
	if *idx+1 >= len(args) {
		return "", exitcode.InvalidArg(fmt.Sprintf("参数 %s 缺少取值", name))
	}
	*idx++
	return args[*idx], nil
}

func parseBoolFlag(name, inline string, hasInline bool) (bool, error) {
	if !hasInline {
		return true, nil
	}
	v, err := strconv.ParseBool(strings.TrimSpace(inline))
	if err != nil {
		return false, exitcode.InvalidArg(fmt.Sprintf("布尔参数 %s 的取值 %q 非法（仅接受 true/false）", name, inline))
	}
	return v, nil
}

func parseNonNegInt(raw, flagName string) (int, error) {
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || v < 0 {
		return 0, exitcode.InvalidArg(fmt.Sprintf("%s 必须是非负整数，收到 %q", flagName, raw))
	}
	return v, nil
}

func parsePosInt(raw, flagName string) (int, error) {
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || v <= 0 {
		return 0, exitcode.InvalidArg(fmt.Sprintf("%s 必须是正整数，收到 %q", flagName, raw))
	}
	return v, nil
}

func parseNonNegInt64(raw, flagName string) (int64, error) {
	v, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || v < 0 {
		return 0, exitcode.InvalidArg(fmt.Sprintf("%s 必须是非负整数，收到 %q", flagName, raw))
	}
	return v, nil
}

func parseFiniteFloat(raw, flagName string) (float64, error) {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, exitcode.InvalidArg(fmt.Sprintf("%s 必须是有限数字，收到 %q", flagName, raw))
	}
	return v, nil
}

func parsePosFloat(raw, flagName string) (float64, error) {
	v, err := parseFiniteFloat(raw, flagName)
	if err != nil || v <= 0 {
		return 0, exitcode.InvalidArg(fmt.Sprintf("%s 必须是正数，收到 %q", flagName, raw))
	}
	return v, nil
}

func parseCSV(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		clean := strings.TrimSpace(part)
		if clean != "" {
			out = append(out, clean)
		}
	}
	return out
}

func (p *posFlags) consume(args []string, idx *int, name, inline string, hasInline bool) (bool, error) {
	switch name {
	case "--x":
		raw, err := consumeFlagValue(args, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		v, err := parseFiniteFloat(raw, name)
		if err != nil {
			return false, err
		}
		p.xSet = true
		p.xVal = v
		return true, nil
	case "--y":
		raw, err := consumeFlagValue(args, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		v, err := parseFiniteFloat(raw, name)
		if err != nil {
			return false, err
		}
		p.ySet = true
		p.yVal = v
		return true, nil
	default:
		return false, nil
	}
}

func (p posFlags) toMap() (map[string]any, bool, error) {
	if !p.xSet && !p.ySet {
		return nil, false, nil
	}
	if p.xSet != p.ySet {
		return nil, false, exitcode.InvalidArg("--x 与 --y 必须成对提供")
	}
	return map[string]any{"x": p.xVal, "y": p.yVal}, true, nil
}

func (r *rawArgsInput) consume(args []string, idx *int, name, inline string, hasInline bool) (bool, error) {
	switch name {
	case "--args-json":
		raw, err := consumeFlagValue(args, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		r.jsonSet = true
		r.jsonVal = raw
		return true, nil
	case "--args-file":
		raw, err := consumeFlagValue(args, idx, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		r.fileSet = true
		r.filePath = raw
		return true, nil
	default:
		return false, nil
	}
}

func (r rawArgsInput) load(sess *ioinput.Session) (map[string]any, bool, error) {
	if r.jsonSet && r.fileSet {
		return nil, false, exitcode.InvalidArg("--args-json 与 --args-file 互斥，不能同时指定")
	}
	text, provided, err := sess.ReadTextOption(r.jsonSet, r.jsonVal, r.fileSet, r.filePath, "args")
	if err != nil {
		return nil, false, err
	}
	if !provided {
		return map[string]any{}, false, nil
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil, false, exitcode.InvalidArg("JSON 参数内容不能为空")
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return nil, false, exitcode.InvalidArg(fmt.Sprintf("解析 JSON 参数失败: %v", err))
	}
	if parsed == nil {
		return nil, false, exitcode.InvalidArg("JSON 参数必须是对象（例如 {\"key\":\"value\"}）")
	}
	return parsed, true, nil
}

func (a *appContext) renderRPCResponse(label, server string, resp protocol.Response) error {
	if a.jsonMode {
		return a.writeJSON(rpcOutput{
			Server: server,
			RID:    resp.RID,
			Tick:   resp.Tick,
			Data:   resp.Data,
		})
	}
	if server != "" {
		_, _ = fmt.Fprintf(a.stdout, "[%s] server=%s tick=%d rid=%s\n", label, server, resp.Tick, resp.RID)
	} else {
		_, _ = fmt.Fprintf(a.stdout, "[%s] tick=%d rid=%s\n", label, resp.Tick, resp.RID)
	}
	if len(resp.Data) > 0 {
		_, _ = fmt.Fprintln(a.stdout, formatCompactJSON(resp.Data))
	}
	return nil
}

func (a *appContext) renderSubmitResult(label string, res service.SubmitResult) error {
	if a.jsonMode {
		return a.writeJSON(res)
	}
	status := "running"
	if res.Completed {
		status = "completed"
	}
	if res.Receipt != nil && res.Receipt.Status != "" {
		status = res.Receipt.Status
	}
	var tags []string
	if res.TaskID != "" {
		tags = append(tags, "task="+res.TaskID)
	}
	tags = append(tags, "status="+status)
	if res.Duplicate {
		tags = append(tags, "duplicate=true")
	}
	if res.Reconciled {
		tags = append(tags, "reconciled=true")
	}
	if res.Tick > 0 {
		tags = append(tags, fmt.Sprintf("tick=%d", res.Tick))
	}
	_, _ = fmt.Fprintf(a.stdout, "[%s] rid=%s %s\n", label, res.RequestID, strings.Join(tags, " "))
	if res.Receipt != nil && len(res.Receipt.Result) > 0 {
		if raw, err := json.Marshal(res.Receipt.Result); err == nil {
			_, _ = fmt.Fprintln(a.stdout, formatCompactJSON(raw))
		}
	} else if len(res.Data) > 0 {
		_, _ = fmt.Fprintln(a.stdout, formatCompactJSON(res.Data))
	}
	return nil
}

func formatCompactJSON(raw []byte) string {
	var buf bytes.Buffer
	if err := json.Indent(&buf, bytes.TrimSpace(raw), "", "  "); err != nil {
		return strings.TrimSpace(string(raw))
	}
	return buf.String()
}

func maskSecret(secret string) string {
	if secret == "" {
		return ""
	}
	return "***"
}

// parseFlagLoop parses service flags, optional raw JSON args flags, and custom flags in a single flat loop.
func (a *appContext) parseFlagLoop(
	rest []string,
	label string,
	rawArgs *rawArgsInput,
	custom func(i *int, name, inline string, hasInline bool) (bool, error),
) (bool, error) {
	afterDoubleDash := false
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if !afterDoubleDash && arg == "--" {
			afterDoubleDash = true
			continue
		}
		if afterDoubleDash || !strings.HasPrefix(arg, "-") || arg == "-" {
			return false, exitcode.InvalidArg(fmt.Sprintf("%s 不支持位置参数 %q", label, arg))
		}
		name, inline, hasInline := splitFlag(arg)
		if custom != nil {
			handled, err := custom(&i, name, inline, hasInline)
			if err != nil {
				return false, err
			}
			if handled {
				continue
			}
		}
		if rawArgs != nil {
			handled, err := rawArgs.consume(rest, &i, name, inline, hasInline)
			if err != nil {
				return false, err
			}
			if handled {
				continue
			}
		}
		handled, wantHelp, err := a.consumeServiceFlag(rest, &i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		if wantHelp {
			return true, nil
		}
		if !handled {
			return false, exitcode.InvalidArg(fmt.Sprintf("%s 不支持参数 %q", label, arg))
		}
	}
	return false, nil
}

// parseCommonFlagLoop parses offline common flags (`--json`, `--data-dir`, `-h`) and custom flags.
func (a *appContext) parseCommonFlagLoop(
	rest []string,
	label string,
	custom func(i *int, name, inline string, hasInline bool) (bool, error),
) (bool, error) {
	afterDoubleDash := false
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if !afterDoubleDash && arg == "--" {
			afterDoubleDash = true
			continue
		}
		if afterDoubleDash || !strings.HasPrefix(arg, "-") || arg == "-" {
			return false, exitcode.InvalidArg(fmt.Sprintf("%s 不支持位置参数 %q", label, arg))
		}
		name, inline, hasInline := splitFlag(arg)
		if custom != nil {
			handled, err := custom(&i, name, inline, hasInline)
			if err != nil {
				return false, err
			}
			if handled {
				continue
			}
		}
		handled, wantHelp, err := a.consumeCommonFlag(rest, &i, name, inline, hasInline)
		if err != nil {
			return false, err
		}
		if wantHelp {
			return true, nil
		}
		if !handled {
			return false, exitcode.InvalidArg(fmt.Sprintf("%s 不支持参数 %q", label, arg))
		}
	}
	return false, nil
}
