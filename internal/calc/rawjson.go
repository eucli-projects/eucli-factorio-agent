package calc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// DataRaw mirrors Factorio's data.raw structure: prototype type -> prototype name -> prototype fields.
type DataRaw map[string]map[string]map[string]any

// ProtoRef identifies a prototype across heterogeneous data.raw type buckets.
type ProtoRef struct {
	Type string
	Name string
}

type collisionBox struct {
	MinX float64
	MinY float64
	MaxX float64
	MaxY float64
}

func parseDataRawJSON(raw []byte) (DataRaw, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("data-raw payload is empty")
	}

	var top map[string]any
	if err := json.Unmarshal(trimmed, &top); err != nil {
		return nil, fmt.Errorf("decode data-raw JSON: %w", err)
	}
	if len(top) == 0 {
		return nil, fmt.Errorf("data-raw JSON object has no prototype buckets")
	}

	out := make(DataRaw, len(top))
	for protoType, rawBucket := range top {
		bucketMap, ok := rawBucket.(map[string]any)
		if !ok {
			// Lua empty tables may serialize as [] in --dump-data output.
			continue
		}
		typedBucket := make(map[string]map[string]any, len(bucketMap))
		for protoName, rawProto := range bucketMap {
			protoMap, ok := rawProto.(map[string]any)
			if !ok {
				continue
			}
			typedBucket[protoName] = protoMap
		}
		out[protoType] = typedBucket
	}
	return out, nil
}

func getString(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	s, _ := v.(string)
	return s
}

func getBool(m map[string]any, key string) (bool, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return false, false
	}
	b, ok := v.(bool)
	return b, ok
}

func toFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, !math.IsNaN(n) && !math.IsInf(n, 0)
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	default:
		return 0, false
	}
}

func toUint64(v any) (uint64, bool) {
	switch n := v.(type) {
	case uint64:
		return n, true
	case int:
		if n < 0 {
			return 0, false
		}
		return uint64(n), true
	case int64:
		if n < 0 {
			return 0, false
		}
		return uint64(n), true
	case float64:
		if n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return uint64(n), true
	case json.Number:
		if u, err := strconv.ParseUint(n.String(), 10, 64); err == nil {
			return u, true
		}
		f, err := n.Float64()
		if err != nil || f < 0 {
			return 0, false
		}
		return uint64(f), true
	default:
		return 0, false
	}
}

func getFloat(m map[string]any, key string) (float64, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	return toFloat64(v)
}

func getInt(m map[string]any, key string) (int, bool) {
	f, ok := getFloat(m, key)
	if !ok {
		return 0, false
	}
	return int(f), true
}

func getMap(m map[string]any, key string) map[string]any {
	v, ok := m[key]
	if !ok || v == nil {
		return nil
	}
	out, _ := v.(map[string]any)
	return out
}

func getSlice(m map[string]any, key string) []any {
	v, ok := m[key]
	if !ok || v == nil {
		return nil
	}
	out, _ := v.([]any)
	return out
}

func getStringSlice(m map[string]any, key string) ([]string, bool) {
	raw, exists := m[key]
	if !exists || raw == nil {
		return nil, false
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(arr))
	for _, elem := range arr {
		if s, ok := elem.(string); ok {
			out = append(out, s)
		}
	}
	return out, true
}

func getFloatSlice(m map[string]any, key string) ([]float64, bool) {
	arr := getSlice(m, key)
	if arr == nil {
		return nil, false
	}
	out := make([]float64, 0, len(arr))
	for _, elem := range arr {
		if f, ok := toFloat64(elem); ok {
			out = append(out, f)
		}
	}
	return out, true
}

func parseCollisionBox(m map[string]any) (collisionBox, bool) {
	raw, exists := m["collision_box"]
	if !exists || raw == nil {
		return collisionBox{}, false
	}
	if pair, ok := raw.([]any); ok && len(pair) == 2 {
		lt, ok1 := parsePoint2D(pair[0])
		rb, ok2 := parsePoint2D(pair[1])
		if ok1 && ok2 {
			return collisionBox{MinX: lt[0], MinY: lt[1], MaxX: rb[0], MaxY: rb[1]}, true
		}
	}
	if obj, ok := raw.(map[string]any); ok {
		lt, ok1 := parsePoint2D(obj["left_top"])
		rb, ok2 := parsePoint2D(obj["right_bottom"])
		if ok1 && ok2 {
			return collisionBox{MinX: lt[0], MinY: lt[1], MaxX: rb[0], MaxY: rb[1]}, true
		}
	}
	return collisionBox{}, false
}

func parsePoint2D(v any) ([2]float64, bool) {
	if arr, ok := v.([]any); ok && len(arr) == 2 {
		x, okX := toFloat64(arr[0])
		y, okY := toFloat64(arr[1])
		return [2]float64{x, y}, okX && okY
	}
	if obj, ok := v.(map[string]any); ok {
		x, okX := getFloat(obj, "x")
		y, okY := getFloat(obj, "y")
		return [2]float64{x, y}, okX && okY
	}
	return [2]float64{}, false
}

func itemKey(itemType, name string) string {
	return itemType + ":" + name
}

func splitItemKey(raw string) (string, string, bool) {
	itemType, name, ok := strings.Cut(raw, ":")
	if !ok || itemType == "" || name == "" {
		return "", raw, false
	}
	return itemType, name, true
}
