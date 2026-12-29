package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/ledger"
	"eucli-factorio-agent/internal/protocol"
)

// Submit records intent in WAL (when configured), dispatches req on the primary RCON lane,
// and optionally performs a bounded wait (up to waitMs, capped at opts.MaxWaitMs) on the read lane.
func (c *Client) Submit(ctx context.Context, req protocol.Request, waitMs int) (SubmitResult, error) {
	if c.transport == nil {
		return SubmitResult{}, exitcode.ConfigErr("NO_TRANSPORT", "未连接 Factorio RCON 服务器", nil)
	}
	if strings.TrimSpace(req.Action) == "" {
		return SubmitResult{}, exitcode.InvalidArg("Submit 需要非空的 action")
	}
	if req.Version == 0 {
		req.Version = protocol.ProtocolVersion
	}
	if strings.TrimSpace(req.RID) == "" {
		req.RID = c.nextRID("op")
	}
	req.ActorID, req.Epoch = c.resolveActorEpoch(req.ActorID, req.Epoch)

	if c.wal != nil {
		dupRes, handled, err := c.prepareWAL(ctx, req, waitMs)
		if err != nil || handled {
			return dupRes, err
		}
	}

	resp, err := c.transport.Call(ctx, req)
	if err != nil {
		if isUncertainError(err) && c.wal != nil {
			_ = c.wal.MarkFinished(req.RID, ledger.StateUncertain, nil, protocol.ErrUncertain)
		} else if c.wal != nil {
			_ = c.wal.MarkFinished(req.RID, ledger.StateNotHappened, nil, exitcode.FromError(err).Code)
		}
		return SubmitResult{}, err
	}
	if !resp.OK {
		errCode := protocol.ErrInternal
		if resp.Error != nil && resp.Error.Code != "" {
			errCode = resp.Error.Code
		}
		if c.wal != nil {
			state := ledger.StateFailed
			if resp.Error != nil && resp.Error.Effect == protocol.EffectNotHappened {
				state = ledger.StateNotHappened
			}
			_ = c.wal.MarkFinished(req.RID, state, resp.Data, errCode)
		}
		return SubmitResult{}, rpcErrorOrInternal(resp.Error)
	}

	return c.settleSubmitResponse(ctx, req.RID, resp, waitMs)
}

func (c *Client) prepareWAL(ctx context.Context, req protocol.Request, waitMs int) (SubmitResult, bool, error) {
	hash, err := ledger.HashRequest(req)
	if err != nil {
		return SubmitResult{}, false, exitcode.InvalidArg(fmt.Sprintf("计算请求哈希失败: %v", err))
	}
	existing, isDup, err := c.wal.Prepare(ledger.Entry{
		RequestID:   req.RID,
		PayloadHash: hash,
		ActorID:     req.ActorID,
		Epoch:       req.Epoch,
		Action:      req.Action,
		State:       ledger.StatePrepared,
	})
	if err != nil {
		return SubmitResult{}, false, err
	}
	if !isDup {
		return SubmitResult{}, false, nil
	}

	switch existing.State {
	case ledger.StateCompleted:
		return SubmitResult{
			RequestID: req.RID,
			TaskID:    existing.TaskID,
			Completed: true,
			Duplicate: true,
			Data:      existing.Result,
		}, true, nil
	case ledger.StateFailed, ledger.StateCancelled, ledger.StateNotHappened:
		return SubmitResult{}, true, exitcode.SourceErr(
			existing.ErrorCode,
			fmt.Sprintf("重复请求 %q 已终结（state=%s）", req.RID, existing.State),
			nil,
		)
	case ledger.StateUncertain:
		rec, rerr := c.ResumeTask(ctx, req.RID)
		if rerr != nil {
			return SubmitResult{}, true, rerr
		}
		return SubmitResult{
			RequestID:  req.RID,
			TaskID:     rec.Entry.TaskID,
			Completed:  rec.Outcome == ledger.OutcomeCompleted,
			Duplicate:  true,
			Reconciled: true,
			Receipt:    rec.Receipt,
			Data:       rec.Entry.Result,
		}, true, nil
	case ledger.StateSubmitted:
		if existing.TaskID != "" {
			receipt, werr := c.WaitTask(ctx, existing.TaskID, waitMs)
			if werr != nil {
				return SubmitResult{}, true, werr
			}
			return SubmitResult{
				RequestID: req.RID,
				TaskID:    existing.TaskID,
				Completed: isTerminalTaskStatus(receipt.Status),
				Duplicate: true,
				Receipt:   &receipt,
			}, true, nil
		}
	}
	return SubmitResult{}, false, nil
}

func (c *Client) settleSubmitResponse(ctx context.Context, rid string, resp protocol.Response, waitMs int) (SubmitResult, error) {
	var receipt protocol.TaskReceipt
	isAsync := false
	if len(resp.Data) > 0 && json.Unmarshal(resp.Data, &receipt) == nil && receipt.TaskID != "" {
		st := strings.ToLower(strings.TrimSpace(receipt.Status))
		if st == "running" || st == "queued" || st == "paused" {
			isAsync = true
		}
	}

	if !isAsync {
		if c.wal != nil {
			_ = c.wal.MarkFinished(rid, ledger.StateCompleted, resp.Data, "")
		}
		return SubmitResult{
			RequestID: rid,
			TaskID:    receipt.TaskID,
			Completed: true,
			Tick:      resp.Tick,
			Data:      resp.Data,
		}, nil
	}

	if c.wal != nil {
		_ = c.wal.MarkSubmitted(rid, receipt.TaskID)
	}
	if waitMs <= 0 {
		return SubmitResult{
			RequestID: rid,
			TaskID:    receipt.TaskID,
			Completed: false,
			Tick:      resp.Tick,
			Receipt:   &receipt,
			Data:      resp.Data,
		}, nil
	}

	finalReceipt, err := c.WaitTask(ctx, receipt.TaskID, waitMs)
	if err != nil {
		return SubmitResult{}, err
	}
	c.syncWALFromReceipt(rid, finalReceipt)
	return SubmitResult{
		RequestID: rid,
		TaskID:    finalReceipt.TaskID,
		Completed: isTerminalTaskStatus(finalReceipt.Status),
		Tick:      finalReceipt.UpdatedTick,
		Receipt:   &finalReceipt,
	}, nil
}

// WaitTask polls ActionTaskStatus on the auxiliary read lane until the task reaches a terminal
// status or the bounded wait window expires (using time.NewTimer, never time.Sleep).
func (c *Client) WaitTask(ctx context.Context, taskID string, waitMs int) (protocol.TaskReceipt, error) {
	if c.transport == nil {
		return protocol.TaskReceipt{}, exitcode.ConfigErr("NO_TRANSPORT", "未连接 Factorio RCON 服务器", nil)
	}
	cleanTask := strings.TrimSpace(taskID)
	if cleanTask == "" {
		return protocol.TaskReceipt{}, exitcode.InvalidArg("WaitTask 需要非空的 task_id")
	}
	if waitMs < 0 {
		waitMs = 0
	}
	if waitMs > c.opts.MaxWaitMs {
		waitMs = c.opts.MaxWaitMs
	}

	deadline := time.Now().Add(time.Duration(waitMs) * time.Millisecond)
	for {
		receipt, err := c.queryTaskStatus(ctx, cleanTask)
		if err != nil {
			return protocol.TaskReceipt{}, err
		}
		if isTerminalTaskStatus(receipt.Status) || waitMs == 0 || !time.Now().Before(deadline) {
			return receipt, nil
		}

		sleepDur := c.opts.PollInterval
		if rem := time.Until(deadline); rem < sleepDur {
			sleepDur = rem
		}
		if sleepDur <= 0 {
			return receipt, nil
		}
		timer := time.NewTimer(sleepDur)
		select {
		case <-ctx.Done():
			timer.Stop()
			return protocol.TaskReceipt{}, ctx.Err()
		case <-timer.C:
		}
	}
}

func (c *Client) queryTaskStatus(ctx context.Context, taskID string) (protocol.TaskReceipt, error) {
	resp, err := c.Read(ctx, protocol.ActionTaskStatus, "", map[string]any{"task_id": taskID})
	if err != nil {
		return protocol.TaskReceipt{}, err
	}
	var receipt protocol.TaskReceipt
	if err := json.Unmarshal(resp.Data, &receipt); err != nil {
		return protocol.TaskReceipt{}, exitcode.InternalErr(fmt.Sprintf("解析 task_status 回执失败: %v", err), err)
	}
	if receipt.TaskID == "" {
		receipt.TaskID = taskID
	}
	return receipt, nil
}

func (c *Client) syncWALFromReceipt(rid string, receipt protocol.TaskReceipt) {
	if c.wal == nil || rid == "" {
		return
	}
	rawResult, _ := json.Marshal(receipt.Result)
	switch strings.ToLower(strings.TrimSpace(receipt.Status)) {
	case "completed":
		_ = c.wal.MarkFinished(rid, ledger.StateCompleted, rawResult, "")
	case "failed":
		code := "TASK_FAILED"
		if receipt.Error != nil && receipt.Error.Code != "" {
			code = receipt.Error.Code
		}
		_ = c.wal.MarkFinished(rid, ledger.StateFailed, rawResult, code)
	case "cancelled":
		_ = c.wal.MarkFinished(rid, ledger.StateCancelled, rawResult, "")
	}
}

func isTerminalTaskStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed", "failed", "cancelled", "not_happened", "idle":
		return true
	default:
		return false
	}
}
