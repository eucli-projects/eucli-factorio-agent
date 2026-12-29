package mcp

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"eucli-factorio-agent/internal/protocol"
)

func invalidArgRPCError(msg string) error {
	return &protocol.RPCError{
		Code:      protocol.ErrInvalidArgument,
		Message:   msg,
		Effect:    protocol.EffectNotHappened,
		Retriable: false,
	}
}

func argString(args map[string]any, key string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func argBool(args map[string]any, key string) (bool, bool, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return false, false, nil
	}
	b, ok := v.(bool)
	if !ok {
		return false, true, invalidArgRPCError(fmt.Sprintf("参数 %q 必须是布尔值", key))
	}
	return b, true, nil
}

func argFloat(args map[string]any, key string) (float64, bool, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return 0, false, nil
	}
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, true, invalidArgRPCError(fmt.Sprintf("参数 %q 必须是有限数值", key))
		}
		return n, true, nil
	case int:
		return float64(n), true, nil
	case int64:
		return float64(n), true, nil
	case json.Number:
		f, err := n.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, true, invalidArgRPCError(fmt.Sprintf("参数 %q 不是合法数值", key))
		}
		return f, true, nil
	default:
		return 0, true, invalidArgRPCError(fmt.Sprintf("参数 %q 必须是数值", key))
	}
}

func argInt(args map[string]any, key string) (int, bool, error) {
	f, ok, err := argFloat(args, key)
	if err != nil || !ok {
		return 0, ok, err
	}
	if math.Trunc(f) != f {
		return 0, true, invalidArgRPCError(fmt.Sprintf("参数 %q 必须是整数", key))
	}
	return int(f), true, nil
}

func argMap(args map[string]any, key string) (map[string]any, bool, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return nil, false, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, true, invalidArgRPCError(fmt.Sprintf("参数 %q 必须是对象", key))
	}
	return m, true, nil
}

func argStringSlice(args map[string]any, key string) ([]string, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return nil, nil
	}
	raw, ok := v.([]any)
	if !ok {
		return nil, invalidArgRPCError(fmt.Sprintf("参数 %q 必须是字符串数组", key))
	}
	out := make([]string, 0, len(raw))
	for _, elem := range raw {
		s, ok := elem.(string)
		if !ok {
			return nil, invalidArgRPCError(fmt.Sprintf("参数 %q 的元素必须全为字符串", key))
		}
		out = append(out, s)
	}
	return out, nil
}

func argStringMap(args map[string]any, key string) (map[string]string, error) {
	m, ok, err := argMap(args, key)
	if err != nil || !ok {
		return nil, err
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		s, ok := v.(string)
		if !ok {
			return nil, invalidArgRPCError(fmt.Sprintf("参数 %q.%s 的值必须是字符串", key, k))
		}
		out[k] = s
	}
	return out, nil
}

func resolveWaitMs(args map[string]any, defaultMs int) (int, error) {
	v, ok, err := argInt(args, "wait_ms")
	if err != nil {
		return 0, err
	}
	if !ok {
		return defaultMs, nil
	}
	if v < 0 {
		return 0, invalidArgRPCError("wait_ms 不能为负数")
	}
	if v > MaxActionWaitMs {
		return MaxActionWaitMs, nil
	}
	return v, nil
}

func extractPosition(args map[string]any) (map[string]any, bool, error) {
	if pos, ok, err := argMap(args, "position"); err != nil {
		return nil, false, err
	} else if ok {
		x, hasX, errX := argFloat(pos, "x")
		if errX != nil {
			return nil, false, errX
		}
		y, hasY, errY := argFloat(pos, "y")
		if errY != nil {
			return nil, false, errY
		}
		if !hasX || !hasY {
			return nil, false, invalidArgRPCError("position 必须同时包含数值字段 x 和 y")
		}
		return map[string]any{"x": x, "y": y}, true, nil
	}
	x, hasX, errX := argFloat(args, "x")
	if errX != nil {
		return nil, false, errX
	}
	y, hasY, errY := argFloat(args, "y")
	if errY != nil {
		return nil, false, errY
	}
	if hasX != hasY {
		return nil, false, invalidArgRPCError("坐标 x 和 y 必须成对提供")
	}
	if !hasX {
		return nil, false, nil
	}
	return map[string]any{"x": x, "y": y}, true, nil
}

func copyKeys(src map[string]any, keys ...string) map[string]any {
	out := make(map[string]any, len(keys))
	for _, k := range keys {
		if v, ok := src[k]; ok && v != nil {
			out[k] = v
		}
	}
	return out
}
