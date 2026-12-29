package ledger

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/protocol"
)

func parseWALBytes(raw []byte) (map[string]Entry, int, bool, error) {
	entries := make(map[string]Entry)
	if len(raw) == 0 {
		return entries, 0, false, nil
	}

	normalized := bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
	hasTrailingNL := bytes.HasSuffix(normalized, []byte("\n"))
	lines := strings.Split(string(normalized), "\n")

	lastNonEmpty := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			lastNonEmpty = i
			break
		}
	}
	if lastNonEmpty < 0 {
		return entries, 0, false, nil
	}

	validCount := 0
	truncatedTail := false
	for i := 0; i <= lastNonEmpty; i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" {
			continue
		}
		var e Entry
		if err := json.Unmarshal([]byte(trimmed), &e); err != nil {
			if i == lastNonEmpty && isTruncatedJSONLine(trimmed, hasTrailingNL) {
				truncatedTail = true
				break
			}
			return nil, 0, false, exitcode.ConfigErr(
				"LEDGER_CORRUPT",
				fmt.Sprintf("WAL 账本第 %d 行 JSON 损坏（拒绝静默跳过）: %v", i+1, err),
				err,
			)
		}
		if err := validateStoredEntry(e); err != nil {
			return nil, 0, false, exitcode.ConfigErr(
				"LEDGER_CORRUPT",
				fmt.Sprintf("WAL 账本第 %d 行字段非法: %v", i+1, err),
				err,
			)
		}
		entries[e.RequestID] = e
		validCount++
	}
	return entries, validCount, truncatedTail, nil
}

func isTruncatedJSONLine(trimmed string, hasTrailingNL bool) bool {
	if !strings.HasPrefix(trimmed, "{") {
		return false
	}
	if !hasTrailingNL {
		return true
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	var dummy map[string]any
	err := dec.Decode(&dummy)
	return errors.Is(err, io.ErrUnexpectedEOF)
}

func normalizePrepareEntry(entry Entry) (Entry, error) {
	entry.RequestID = strings.TrimSpace(entry.RequestID)
	entry.Action = strings.TrimSpace(entry.Action)
	entry.ActorID = strings.TrimSpace(entry.ActorID)
	if entry.RequestID == "" {
		return Entry{}, exitcode.InvalidArg("WAL Prepare 需要非空的 request_id")
	}
	if strings.ContainsAny(entry.RequestID, "\r\n\t ") {
		return Entry{}, exitcode.InvalidArg(fmt.Sprintf("request_id %q 不能包含空白或换行字符", entry.RequestID))
	}
	if entry.Action == "" {
		return Entry{}, exitcode.InvalidArg("WAL Prepare 需要非空的 action")
	}
	if entry.State == "" {
		entry.State = StatePrepared
	} else if entry.State != StatePrepared {
		return Entry{}, exitcode.InvalidArg(fmt.Sprintf("WAL Prepare 初始状态必须为 %q，收到 %q", StatePrepared, entry.State))
	}
	entry.PayloadHash = strings.TrimSpace(entry.PayloadHash)
	if entry.PayloadHash == "" {
		computed, err := HashPayload(entry.ActorID, entry.Epoch, entry.Action, nil)
		if err != nil {
			return Entry{}, exitcode.InternalErr("计算默认载荷哈希失败", err)
		}
		entry.PayloadHash = computed
	}
	entry.UpdatedAt = time.Now().UTC()
	return entry, nil
}

func sameIdempotentIntent(existing, incoming Entry) bool {
	return existing.PayloadHash == incoming.PayloadHash &&
		existing.Action == incoming.Action &&
		existing.ActorID == incoming.ActorID &&
		existing.Epoch == incoming.Epoch
}

func idempotencyClashError(requestID string, existing, incoming Entry) error {
	rpcErr := &protocol.RPCError{
		Code:      protocol.ErrIdempotencyClash,
		Message:   fmt.Sprintf("request_id %q 已绑定不同载荷或动作，拒绝复用（existing_action=%s, incoming_action=%s）", requestID, existing.Action, incoming.Action),
		Effect:    protocol.EffectNotHappened,
		Retriable: false,
		Details: map[string]any{
			"request_id":            requestID,
			"existing_payload_hash": existing.PayloadHash,
			"incoming_payload_hash": incoming.PayloadHash,
		},
		Hint: "为新请求生成全新唯一的 request_id，禁止复用旧 request_id 提交不同载荷",
	}
	appErr := rpcErr.ToAppError()
	appErr.Cause = rpcErr
	return appErr
}

func validateStoredEntry(e Entry) error {
	if strings.TrimSpace(e.RequestID) == "" {
		return errors.New("missing request_id")
	}
	if strings.TrimSpace(e.Action) == "" {
		return errors.New("missing action")
	}
	switch e.State {
	case StatePrepared, StateSubmitted, StateCompleted, StateFailed, StateCancelled, StateUncertain, StateNotHappened:
		return nil
	default:
		return fmt.Errorf("unknown state %q", e.State)
	}
}

func isTerminalState(s State) bool {
	switch s {
	case StateCompleted, StateFailed, StateCancelled, StateNotHappened:
		return true
	default:
		return false
	}
}

func isFinishableTargetState(s State) bool {
	switch s {
	case StateCompleted, StateFailed, StateCancelled, StateUncertain, StateNotHappened:
		return true
	default:
		return false
	}
}

func cloneEntry(e Entry) *Entry {
	cp := e
	if len(e.Result) > 0 {
		cp.Result = append(json.RawMessage(nil), e.Result...)
	}
	return &cp
}
