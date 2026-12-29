package protocol

import (
	"encoding/json"
	"fmt"
	"strings"

	"eucli-factorio-agent/internal/identity"
)

// FormatCommand encodes a Request into a single-line Factorio custom command `/efa <json>`.
func FormatCommand(req Request) (string, error) {
	if req.Version == 0 {
		req.Version = ProtocolVersion
	}
	if strings.TrimSpace(req.RID) == "" {
		return "", fmt.Errorf("request rid must not be empty")
	}
	if strings.TrimSpace(req.Action) == "" {
		return "", fmt.Errorf("request action must not be empty")
	}
	if strings.ContainsAny(req.RID, ":\r\n ") {
		return "", fmt.Errorf("request rid %q contains forbidden framing characters", req.RID)
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return "", fmt.Errorf("marshal protocol request: %w", err)
	}
	return "/" + identity.ModCommand + " " + string(raw), nil
}

// ExtractResponse parses the framed `EUCLI_RPC:<rid>:<json>` line from raw RCON console output,
// safely ignoring unrelated server/mod console messages on other lines.
func ExtractResponse(rawOutput, expectedRID string) (Response, error) {
	marker := identity.ResponsePrefix + expectedRID + ":"
	normalized := strings.ReplaceAll(rawOutput, "\r\n", "\n")
	for _, line := range strings.Split(normalized, "\n") {
		idx := strings.Index(line, marker)
		if idx < 0 {
			continue
		}
		payload := strings.TrimSpace(line[idx+len(marker):])
		var resp Response
		if err := json.Unmarshal([]byte(payload), &resp); err != nil {
			return Response{}, fmt.Errorf("decode response json for rid %q: %w", expectedRID, err)
		}
		if resp.RID != expectedRID {
			return Response{}, fmt.Errorf("mismatched response rid: got %q want %q", resp.RID, expectedRID)
		}
		return resp, nil
	}
	return Response{}, fmt.Errorf("framed response marker %q not found in output", marker)
}
