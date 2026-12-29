package ledger

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/protocol"
	"eucli-factorio-agent/internal/rcon"
)

// ReconcileOutcome classifies the authoritative mod-side resolution of an uncertain write entry.
type ReconcileOutcome string

const (
	OutcomeCompleted   ReconcileOutcome = "completed"
	OutcomeFailed      ReconcileOutcome = "failed"
	OutcomeCancelled   ReconcileOutcome = "cancelled"
	OutcomeNotHappened ReconcileOutcome = "not_happened"
	OutcomeInProgress  ReconcileOutcome = "in_progress"
)

// ReconcileResult holds the safely converged WAL Entry and optional authoritative TaskReceipt.
type ReconcileResult struct {
	Entry   Entry                 `json:"entry"`
	Outcome ReconcileOutcome      `json:"outcome"`
	Receipt *protocol.TaskReceipt `json:"receipt,omitempty"`
	Hint    string                `json:"hint,omitempty"`
}

type taskStatusEnvelope struct {
	Found *bool `json:"found,omitempty"`
	protocol.TaskReceipt
}

// Reconcile queries the mod via strictly read-only transport.Read(ActionTaskStatus) to safely
// converge a StateUncertain entry into completed/failed/cancelled/not_happened (or submitted if
// still running). It NEVER invokes transport.Call and NEVER replays mutating operations.
func Reconcile(ctx context.Context, transport rcon.Transport, entry Entry) (ReconcileResult, error) {
	if transport == nil {
		return ReconcileResult{}, exitcode.InvalidArg("Reconcile 需要非空的 rcon.Transport")
	}
	if strings.TrimSpace(entry.RequestID) == "" {
		return ReconcileResult{}, exitcode.InvalidArg("Reconcile 需要非空的 entry.RequestID")
	}
	if res, done := alreadyTerminalReconcile(entry); done {
		return res, nil
	}
	if entry.State != StateUncertain {
		return ReconcileResult{}, exitcode.InvalidArg(
			fmt.Sprintf("仅 %q 状态条目需要执行对账，当前状态为 %q", StateUncertain, entry.State),
		)
	}

	args := map[string]any{"rid": entry.RequestID}
	if entry.TaskID != "" {
		args["task_id"] = entry.TaskID
	}
	resp, err := transport.Read(ctx, protocol.Request{
		Version: protocol.ProtocolVersion,
		RID:     "reconcile-" + entry.RequestID,
		ActorID: entry.ActorID,
		Epoch:   entry.Epoch,
		Action:  protocol.ActionTaskStatus,
		Args:    args,
	})
	if err != nil {
		return ReconcileResult{}, err
	}
	if !resp.OK {
		return handleTaskStatusError(entry, resp.Error)
	}
	return interpretTaskStatusData(entry, resp.Data)
}

// ReconcileAndPersist runs Reconcile for requestID and commits the converged state into store.
func ReconcileAndPersist(ctx context.Context, store Store, transport rcon.Transport, requestID string) (ReconcileResult, error) {
	if store == nil {
		return ReconcileResult{}, exitcode.InvalidArg("ReconcileAndPersist 需要非空的 ledger.Store")
	}
	entry, found, err := store.Lookup(requestID)
	if err != nil {
		return ReconcileResult{}, err
	}
	if !found {
		return ReconcileResult{}, exitcode.NotFoundErr("LEDGER_ENTRY_NOT_FOUND", fmt.Sprintf("WAL 账本中不存在 request_id=%q", requestID))
	}

	res, err := Reconcile(ctx, transport, *entry)
	if err != nil {
		return ReconcileResult{}, err
	}
	switch res.Outcome {
	case OutcomeCompleted, OutcomeFailed, OutcomeCancelled, OutcomeNotHappened:
		if res.Entry.TaskID != "" && entry.TaskID == "" {
			if err := store.MarkSubmitted(entry.RequestID, res.Entry.TaskID); err != nil {
				return ReconcileResult{}, err
			}
		}
		if err := store.MarkFinished(entry.RequestID, res.Entry.State, res.Entry.Result, res.Entry.ErrorCode); err != nil {
			return ReconcileResult{}, err
		}
	case OutcomeInProgress:
		if res.Entry.TaskID != "" {
			if err := store.MarkSubmitted(entry.RequestID, res.Entry.TaskID); err != nil {
				return ReconcileResult{}, err
			}
		}
	}
	return res, nil
}

func alreadyTerminalReconcile(entry Entry) (ReconcileResult, bool) {
	switch entry.State {
	case StateCompleted:
		return ReconcileResult{Entry: entry, Outcome: OutcomeCompleted}, true
	case StateFailed:
		return ReconcileResult{Entry: entry, Outcome: OutcomeFailed}, true
	case StateCancelled:
		return ReconcileResult{Entry: entry, Outcome: OutcomeCancelled}, true
	case StateNotHappened:
		return ReconcileResult{Entry: entry, Outcome: OutcomeNotHappened}, true
	default:
		return ReconcileResult{}, false
	}
}

func handleTaskStatusError(entry Entry, rpcErr *protocol.RPCError) (ReconcileResult, error) {
	if rpcErr == nil {
		return ReconcileResult{}, exitcode.InternalErr("模组 task_status 返回失败但缺少错误详情", nil)
	}
	switch strings.ToUpper(strings.TrimSpace(rpcErr.Code)) {
	case "NOT_FOUND", "TASK_NOT_FOUND", "UNKNOWN_TASK":
		return convergeNotHappened(entry), nil
	default:
		appErr := rpcErr.ToAppError()
		appErr.Cause = rpcErr
		return ReconcileResult{}, appErr
	}
}

func interpretTaskStatusData(entry Entry, raw json.RawMessage) (ReconcileResult, error) {
	var env taskStatusEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return ReconcileResult{}, exitcode.InternalErr(fmt.Sprintf("解析 task_status 响应失败: %v", err), err)
	}
	if env.Found != nil && !*env.Found {
		return convergeNotHappened(entry), nil
	}

	receipt := env.TaskReceipt
	updated := entry
	updated.UpdatedAt = time.Now().UTC()
	if receipt.TaskID != "" {
		updated.TaskID = receipt.TaskID
	}

	switch strings.ToLower(strings.TrimSpace(receipt.Status)) {
	case "completed":
		updated.State = StateCompleted
		updated.ErrorCode = ""
		updated.Result = marshalOptionalMap(receipt.Result)
		return ReconcileResult{Entry: updated, Outcome: OutcomeCompleted, Receipt: &receipt}, nil
	case "failed":
		updated.State = StateFailed
		updated.Result = marshalOptionalMap(receipt.Result)
		if receipt.Error != nil && receipt.Error.Code != "" {
			updated.ErrorCode = receipt.Error.Code
		} else {
			updated.ErrorCode = "TASK_FAILED"
		}
		return ReconcileResult{Entry: updated, Outcome: OutcomeFailed, Receipt: &receipt}, nil
	case "cancelled":
		updated.State = StateCancelled
		if receipt.Error != nil {
			updated.ErrorCode = receipt.Error.Code
		} else {
			updated.ErrorCode = ""
		}
		updated.Result = marshalOptionalMap(receipt.Result)
		return ReconcileResult{Entry: updated, Outcome: OutcomeCancelled, Receipt: &receipt}, nil
	case "not_found", "not_happened":
		return convergeNotHappened(entry), nil
	case "queued", "running", "paused":
		updated.State = StateSubmitted
		updated.ErrorCode = ""
		return ReconcileResult{
			Entry:   updated,
			Outcome: OutcomeInProgress,
			Receipt: &receipt,
			Hint:    "任务已在模组中运行或排队；请等待完成或显式取消，切勿重复下发",
		}, nil
	default:
		return ReconcileResult{}, exitcode.InternalErr(
			fmt.Sprintf("task_status 返回未知任务状态 %q，保持 uncertain 拒绝猜测", receipt.Status),
			nil,
		)
	}
}

func convergeNotHappened(entry Entry) ReconcileResult {
	updated := entry
	updated.State = StateNotHappened
	updated.ErrorCode = string(protocol.EffectNotHappened)
	updated.Result = nil
	updated.UpdatedAt = time.Now().UTC()
	return ReconcileResult{
		Entry:   updated,
		Outcome: OutcomeNotHappened,
		Hint:    "模组确认该写请求从未落地（not_happened），如需重试请使用新的 request_id",
	}
}

func marshalOptionalMap(m map[string]any) json.RawMessage {
	if len(m) == 0 {
		return nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return nil
	}
	return json.RawMessage(raw)
}
