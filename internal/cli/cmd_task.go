package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/ioinput"
	"eucli-factorio-agent/internal/ledger"
	"eucli-factorio-agent/internal/protocol"
	"eucli-factorio-agent/internal/service"
)

func (a *appContext) cmdTask(args []string) error {
	if len(args) == 0 {
		return printSubcommandHelp(a.stdout, "task")
	}
	first := args[0]
	if first == "-h" || first == "--help" {
		return printSubcommandHelp(a.stdout, "task")
	}
	sub := strings.ToLower(first)
	rest := args[1:]
	switch sub {
	case "wait":
		return a.cmdTaskWait(rest)
	case "status":
		return a.cmdTaskStatus(rest)
	case "cancel":
		return a.cmdTaskCancel(rest)
	case "resume":
		return a.cmdTaskResume(rest)
	case "uncertain":
		return a.cmdTaskUncertain(rest)
	case "queue":
		return a.cmdTaskQueue(rest)
	default:
		return exitcode.InvalidArg(fmt.Sprintf("task 未知子命令 %q（支持 wait / status / cancel / resume / uncertain / queue）", first))
	}
}

func (a *appContext) cmdTaskWait(rest []string) error {
	var taskID string
	wantHelp, err := a.parseFlagLoop(rest, "task wait", nil, func(i *int, name, inline string, hasInline bool) (bool, error) {
		if name == "--task-id" {
			v, err := consumeFlagValue(rest, i, name, inline, hasInline)
			if err != nil {
				return false, err
			}
			taskID = strings.TrimSpace(v)
			return true, nil
		}
		return false, nil
	})
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "task")
	}
	if taskID == "" {
		return exitcode.InvalidArg("task wait 缺少必填参数 --task-id")
	}

	waitMs := service.DefaultMaxWaitMs
	if a.waitMsSet {
		waitMs = a.waitMs
	}

	svc, err := a.openService()
	if err != nil {
		return err
	}
	defer func() { _ = svc.Close() }()

	receipt, err := svc.WaitTask(context.Background(), taskID, waitMs)
	if err != nil {
		return err
	}
	if a.jsonMode {
		return a.writeJSON(receipt)
	}
	_, _ = fmt.Fprintf(a.stdout, "[task wait] task=%s actor=%s action=%s status=%s tick=%d\n",
		receipt.TaskID, receipt.ActorID, receipt.Action, receipt.Status, receipt.UpdatedTick)
	if len(receipt.Result) > 0 {
		if raw, merr := json.Marshal(receipt.Result); merr == nil {
			_, _ = fmt.Fprintln(a.stdout, formatCompactJSON(raw))
		}
	}
	return nil
}

func (a *appContext) cmdTaskStatus(rest []string) error {
	var taskID string
	wantHelp, err := a.parseFlagLoop(rest, "task status", nil, func(i *int, name, inline string, hasInline bool) (bool, error) {
		if name == "--task-id" {
			v, err := consumeFlagValue(rest, i, name, inline, hasInline)
			if err != nil {
				return false, err
			}
			taskID = strings.TrimSpace(v)
			return true, nil
		}
		return false, nil
	})
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "task")
	}

	reqArgs := map[string]any{}
	if taskID != "" {
		reqArgs["task_id"] = taskID
	}
	if a.rid != "" {
		reqArgs["rid"] = a.rid
	}
	actorID := a.resolveActorID()
	if actorID != "" {
		reqArgs["actor_id"] = actorID
	}

	svc, err := a.openService()
	if err != nil {
		return err
	}
	defer func() { _ = svc.Close() }()

	if taskID == "" && a.rid == "" && actorID == "" && svc.ActiveLease().ActorID == "" {
		return exitcode.InvalidArg("task status 需要至少提供 --task-id、--rid 或 --actor 之一")
	}

	resp, err := svc.Read(context.Background(), protocol.ActionTaskStatus, actorID, reqArgs)
	if err != nil {
		return err
	}
	return a.renderRPCResponse("task status", svc.ServerName(), resp)
}

func (a *appContext) cmdTaskCancel(rest []string) error {
	var reason string
	cancelCrafting := false

	wantHelp, err := a.parseFlagLoop(rest, "task cancel", nil, func(i *int, name, inline string, hasInline bool) (bool, error) {
		switch name {
		case "--reason":
			v, err := consumeFlagValue(rest, i, name, inline, hasInline)
			if err != nil {
				return false, err
			}
			reason = v
			return true, nil
		case "--cancel-crafting":
			v, err := parseBoolFlag(name, inline, hasInline)
			if err != nil {
				return false, err
			}
			cancelCrafting = v
			return true, nil
		default:
			return false, nil
		}
	})
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "task")
	}

	svc, err := a.openService()
	if err != nil {
		return err
	}
	defer func() { _ = svc.Close() }()

	resp, err := svc.CancelTask(context.Background(), a.resolveActorID(), a.epoch, reason, cancelCrafting)
	if err != nil {
		return err
	}
	return a.renderRPCResponse("task cancel", svc.ServerName(), resp)
}

func (a *appContext) cmdTaskResume(rest []string) error {
	wantHelp, err := a.parseFlagLoop(rest, "task resume", nil, nil)
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "task")
	}
	if a.rid == "" {
		return exitcode.InvalidArg("task resume 缺少必填参数 --rid <RID>")
	}

	svc, err := a.openService()
	if err != nil {
		return err
	}
	defer func() { _ = svc.Close() }()

	// Strictly read-only WAL reconciliation — NEVER replays mutating operations.
	res, err := svc.ResumeTask(context.Background(), a.rid)
	if err != nil {
		return err
	}
	if a.jsonMode {
		return a.writeJSON(res)
	}
	_, _ = fmt.Fprintf(a.stdout, "[task resume] rid=%s outcome=%s state=%s task=%s\n",
		res.Entry.RequestID, res.Outcome, res.Entry.State, res.Entry.TaskID)
	if res.Hint != "" {
		_, _ = fmt.Fprintf(a.stdout, "提示: %s\n", res.Hint)
	}
	return nil
}

func (a *appContext) cmdTaskUncertain(rest []string) error {
	wantHelp, err := a.parseFlagLoop(rest, "task uncertain", nil, nil)
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "task")
	}

	svc, err := a.openOfflineService()
	if err != nil {
		return err
	}
	defer func() { _ = svc.Close() }()

	entries, err := svc.ListUncertain(a.resolveActorID())
	if err != nil {
		return err
	}
	if entries == nil {
		entries = []ledger.Entry{}
	}
	if a.jsonMode {
		return a.writeJSON(map[string]any{
			"count":   len(entries),
			"entries": entries,
		})
	}
	if len(entries) == 0 {
		_, _ = fmt.Fprintln(a.stdout, "无待对账的 uncertain 写操作条目")
		return nil
	}
	_, _ = fmt.Fprintf(a.stdout, "待对账 uncertain 条目 (%d):\n", len(entries))
	for _, e := range entries {
		_, _ = fmt.Fprintf(a.stdout, "  rid=%s actor=%s action=%s state=%s updated=%s\n",
			e.RequestID, e.ActorID, e.Action, e.State, e.UpdatedAt.Format("2006-01-02T15:04:05Z07:00"))
	}
	return nil
}

func (a *appContext) cmdTaskQueue(rest []string) error {
	var rawArgs rawArgsInput
	wantHelp, err := a.parseFlagLoop(rest, "task queue", &rawArgs, nil)
	if err != nil {
		return err
	}
	if wantHelp {
		return printSubcommandHelp(a.stdout, "task")
	}
	args, provided, err := rawArgs.load(ioinput.NewSession(a.stdin))
	if err != nil {
		return err
	}
	if !provided || len(args) == 0 {
		return exitcode.InvalidArg("task queue 必须通过 --args-file <PATH|-> 或 --args-json <JSON> 提供队列步骤")
	}
	return a.submitActorAction("task queue", protocol.ActionQueueSubmit, args)
}
