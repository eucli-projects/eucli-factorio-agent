package rcon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"eucli-factorio-agent/internal/protocol"
)

const (
	chunkEnvelopeReserve = 192
	maxChunkParts        = 4096
)

type chunkedEnvelope struct {
	ChunkID    string `json:"chunk_id"`
	Total      int    `json:"total"`
	TotalBytes int    `json:"total_bytes,omitempty"`
	Mode       string `json:"mode,omitempty"` // "" or "data" (default) | "response"
}

type chunkPartPayload struct {
	ChunkID string `json:"chunk_id,omitempty"`
	Index   int    `json:"index,omitempty"`
	Total   int    `json:"total,omitempty"`
	Data    string `json:"data"`
}

// SplitUTF8 splits s into contiguous chunks each <= maxBytes without ever bisecting a multi-byte UTF-8 rune.
func SplitUTF8(s string, maxBytes int) []string {
	if s == "" {
		return nil
	}
	if maxBytes < utf8.UTFMax {
		maxBytes = utf8.UTFMax
	}
	if len(s) <= maxBytes {
		return []string{s}
	}

	var chunks []string
	offset := 0
	for offset < len(s) {
		remaining := len(s) - offset
		if remaining <= maxBytes {
			chunks = append(chunks, s[offset:])
			break
		}
		end := offset + maxBytes
		for end > offset && !utf8.RuneStart(s[end]) {
			end--
		}
		if end == offset {
			_, size := utf8.DecodeRuneInString(s[offset:])
			end = offset + size
		}
		chunks = append(chunks, s[offset:end])
		offset = end
	}
	return chunks
}

func chunkUploadBudget(threshold int) int {
	if threshold <= chunkEnvelopeReserve+2*utf8.UTFMax {
		half := threshold / 2
		if half < utf8.UTFMax {
			return utf8.UTFMax
		}
		return half
	}
	// Reserve half of remaining budget to absorb JSON string escaping overhead (e.g., quotes/backslashes).
	return (threshold - chunkEnvelopeReserve) / 2
}

func isChunkTransportAction(action string) bool {
	switch action {
	case protocol.ActionChunkPut, protocol.ActionChunkCommit, protocol.ActionChunkGet:
		return true
	default:
		return false
	}
}

func (c *Client) sendChunkedRequest(
	ctx context.Context,
	lane *rconLane,
	req protocol.Request,
	allowPostSendRetry bool,
) (protocol.Response, error) {
	rawReq, err := json.Marshal(req)
	if err != nil {
		return protocol.Response{}, invalidArgError(fmt.Sprintf("marshal chunked request: %v", err))
	}

	parts := SplitUTF8(string(rawReq), chunkUploadBudget(c.cfg.ChunkThreshold))
	chunkID := "up-" + req.RID
	for i, part := range parts {
		putReq := protocol.Request{
			Version: protocol.ProtocolVersion,
			RID:     fmt.Sprintf("%s-cp-%d", req.RID, i+1),
			ActorID: req.ActorID,
			Epoch:   req.Epoch,
			Action:  protocol.ActionChunkPut,
			Args: map[string]any{
				"chunk_id": chunkID,
				"index":    i + 1,
				"total":    len(parts),
				"data":     part,
			},
		}
		putResp, putErr := c.execSingleCommand(ctx, lane, putReq, true)
		if putErr != nil {
			return protocol.Response{}, putErr
		}
		if !putResp.OK {
			return protocol.Response{}, modRejectedError("chunk_put", putResp.Error)
		}
	}

	commitReq := protocol.Request{
		Version: protocol.ProtocolVersion,
		RID:     req.RID,
		ActorID: req.ActorID,
		Epoch:   req.Epoch,
		Action:  protocol.ActionChunkCommit,
		Args: map[string]any{
			"chunk_id": chunkID,
			"total":    len(parts),
		},
	}
	resp, err := c.execSingleCommand(ctx, lane, commitReq, allowPostSendRetry)
	if err != nil {
		return protocol.Response{}, err
	}
	return c.reassembleIfChunked(ctx, lane, req, resp)
}

func detectChunkedEnvelope(raw json.RawMessage) (chunkedEnvelope, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return chunkedEnvelope{}, false
	}
	var env chunkedEnvelope
	if json.Unmarshal(trimmed, &env) != nil || strings.TrimSpace(env.ChunkID) == "" {
		return chunkedEnvelope{}, false
	}
	return env, true
}

func (c *Client) reassembleIfChunked(
	ctx context.Context,
	lane *rconLane,
	req protocol.Request,
	resp protocol.Response,
) (protocol.Response, error) {
	if !resp.OK || len(resp.Data) == 0 {
		return resp, nil
	}
	env, isChunked := detectChunkedEnvelope(resp.Data)
	if !isChunked {
		return resp, nil
	}
	if env.Total <= 0 || env.Total > maxChunkParts {
		return protocol.Response{}, wrapRPCError(&protocol.RPCError{
			Code:      protocol.ErrInternal,
			Message:   fmt.Sprintf("invalid downlink chunk count %d for chunk_id %q", env.Total, env.ChunkID),
			Effect:    protocol.EffectNotHappened,
			Retriable: false,
		})
	}

	var assembled strings.Builder
	if env.TotalBytes > 0 && env.TotalBytes <= c.cfg.MaxFrameBytes {
		assembled.Grow(env.TotalBytes)
	}

	for i := 1; i <= env.Total; i++ {
		getReq := protocol.Request{
			Version: protocol.ProtocolVersion,
			RID:     fmt.Sprintf("%s-cg-%d", req.RID, i),
			ActorID: req.ActorID,
			Epoch:   req.Epoch,
			Action:  protocol.ActionChunkGet,
			Args: map[string]any{
				"chunk_id": env.ChunkID,
				"index":    i,
			},
		}
		partResp, err := c.execSingleCommand(ctx, lane, getReq, true)
		if err != nil {
			return protocol.Response{}, err
		}
		if !partResp.OK {
			return protocol.Response{}, modRejectedError("chunk_get", partResp.Error)
		}
		partData, err := extractChunkPartData(partResp.Data)
		if err != nil {
			return protocol.Response{}, err
		}
		if assembled.Len()+len(partData) > c.cfg.MaxFrameBytes {
			return protocol.Response{}, wrapRPCError(&protocol.RPCError{
				Code:      protocol.ErrInternal,
				Message:   fmt.Sprintf("reassembled chunked response exceeds max frame limit %d", c.cfg.MaxFrameBytes),
				Effect:    protocol.EffectNotHappened,
				Retriable: false,
			})
		}
		assembled.WriteString(partData)
	}

	rawAssembled := []byte(assembled.String())
	if !json.Valid(rawAssembled) {
		return protocol.Response{}, wrapRPCError(&protocol.RPCError{
			Code:      protocol.ErrInternal,
			Message:   fmt.Sprintf("reassembled chunk_id %q is not valid JSON", env.ChunkID),
			Effect:    protocol.EffectNotHappened,
			Retriable: false,
		})
	}
	if strings.EqualFold(env.Mode, "response") {
		var full protocol.Response
		if err := json.Unmarshal(rawAssembled, &full); err != nil {
			return protocol.Response{}, wrapRPCError(&protocol.RPCError{
				Code:      protocol.ErrInternal,
				Message:   fmt.Sprintf("decode reassembled response envelope: %v", err),
				Effect:    protocol.EffectNotHappened,
				Retriable: false,
			})
		}
		if full.RID != req.RID {
			return protocol.Response{}, wrapRPCError(&protocol.RPCError{
				Code:      protocol.ErrInternal,
				Message:   fmt.Sprintf("reassembled response rid mismatch: got %q want %q", full.RID, req.RID),
				Effect:    protocol.EffectNotHappened,
				Retriable: false,
			})
		}
		return full, nil
	}

	resp.Data = json.RawMessage(rawAssembled)
	return resp, nil
}

func extractChunkPartData(raw json.RawMessage) (string, error) {
	var payload chunkPartPayload
	if err := json.Unmarshal(raw, &payload); err == nil {
		return payload.Data, nil
	}
	var direct string
	if err := json.Unmarshal(raw, &direct); err == nil {
		return direct, nil
	}
	return "", wrapRPCError(&protocol.RPCError{
		Code:      protocol.ErrInternal,
		Message:   "chunk_get response data did not contain a chunk payload",
		Effect:    protocol.EffectNotHappened,
		Retriable: false,
	})
}

func modRejectedError(stage string, rpcErr *protocol.RPCError) error {
	if rpcErr != nil {
		return wrapRPCError(rpcErr)
	}
	return wrapRPCError(&protocol.RPCError{
		Code:      protocol.ErrInternal,
		Message:   fmt.Sprintf("mod rejected %s without structured error", stage),
		Effect:    protocol.EffectNotHappened,
		Retriable: false,
	})
}
