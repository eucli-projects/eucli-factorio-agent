package ledger

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"eucli-factorio-agent/internal/datadir"
	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/identity"
	"eucli-factorio-agent/internal/protocol"
)

const (
	DefaultCompactionMinLines = 64
	DefaultCompactionRatio    = 2
)

// WAL implements Store as a crash-safe JSON-Lines write-ahead idempotency ledger
// serialized across processes via datadir.WithWriteLock and compacted via atomic renames.
type WAL struct {
	dir               datadir.Resolved
	mu                sync.Mutex
	entries           map[string]Entry
	lineCount         int
	compactionMinLine int
	compactionRatio   int
}

// NewWAL opens (or creates lazily on first write) the durable WAL ledger inside dir.
// A truncated partial trailing line from an interrupted write is self-healed atomically;
// any mid-file JSON or schema corruption fails fast.
func NewWAL(dir datadir.Resolved) (*WAL, error) {
	if strings.TrimSpace(dir.Path) == "" {
		return nil, exitcode.ConfigErr("DATA_DIR_INVALID", "WAL 数据目录路径不能为空", nil)
	}
	w := &WAL{
		dir:               dir,
		entries:           make(map[string]Entry),
		compactionMinLine: DefaultCompactionMinLines,
		compactionRatio:   DefaultCompactionRatio,
	}
	if err := w.recoverOnOpen(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *WAL) ledgerPath() string {
	return filepath.Join(w.dir.Path, identity.LedgerFileName)
}

func (w *WAL) recoverOnOpen() error {
	if _, err := os.Stat(w.ledgerPath()); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return exitcode.ConfigErr("LEDGER_READ_FAILED", fmt.Sprintf("无法访问 WAL 账本文件: %v", err), err)
	}
	return w.dir.WithWriteLock(func() error {
		healed, err := w.reloadLocked()
		if err != nil {
			return err
		}
		if healed {
			return w.writeSnapshotLocked()
		}
		return nil
	})
}

// PrepareRequest hashes req canonically and delegates to Prepare.
func (w *WAL) PrepareRequest(req protocol.Request) (*Entry, bool, error) {
	hash, err := HashRequest(req)
	if err != nil {
		return nil, false, exitcode.InvalidArg(fmt.Sprintf("无法计算请求载荷哈希: %v", err))
	}
	return w.Prepare(Entry{
		RequestID:   req.RID,
		PayloadHash: hash,
		ActorID:     req.ActorID,
		Epoch:       req.Epoch,
		Action:      req.Action,
		State:       StatePrepared,
	})
}

// Prepare durably records a write intent before RCON dispatch.
// Identical RequestID + matching payload returns (existing, true, nil);
// identical RequestID + conflicting payload fails fast with protocol.ErrIdempotencyClash (exitcode.Conflict).
func (w *WAL) Prepare(entry Entry) (*Entry, bool, error) {
	prepared, err := normalizePrepareEntry(entry)
	if err != nil {
		return nil, false, err
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	var result *Entry
	var isDup bool
	err = w.dir.WithWriteLock(func() error {
		healed, rerr := w.reloadLocked()
		if rerr != nil {
			return rerr
		}
		if existing, exists := w.entries[prepared.RequestID]; exists {
			if !sameIdempotentIntent(existing, prepared) {
				return idempotencyClashError(prepared.RequestID, existing, prepared)
			}
			if healed {
				if serr := w.writeSnapshotLocked(); serr != nil {
					return serr
				}
			}
			result = cloneEntry(existing)
			isDup = true
			return nil
		}
		w.entries[prepared.RequestID] = prepared
		if perr := w.persistMutationLocked(prepared, healed); perr != nil {
			delete(w.entries, prepared.RequestID)
			return perr
		}
		result = cloneEntry(prepared)
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return result, isDup, nil
}

// MarkSubmitted records that a prepared (or reconciled-active) request was accepted by the mod under taskID.
func (w *WAL) MarkSubmitted(requestID, taskID string) error {
	cleanRID := strings.TrimSpace(requestID)
	cleanTask := strings.TrimSpace(taskID)
	if cleanRID == "" || cleanTask == "" {
		return exitcode.InvalidArg("MarkSubmitted 需要非空的 requestID 与 taskID")
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	return w.dir.WithWriteLock(func() error {
		healed, err := w.reloadLocked()
		if err != nil {
			return err
		}
		cur, ok := w.entries[cleanRID]
		if !ok {
			return exitcode.NotFoundErr("LEDGER_ENTRY_NOT_FOUND", fmt.Sprintf("WAL 账本中不存在 request_id=%q", cleanRID))
		}
		if isTerminalState(cur.State) {
			return exitcode.ConflictErr(
				"LEDGER_STATE_CONFLICT",
				fmt.Sprintf("request_id=%q 已处于终态 %q，拒绝转为 submitted", cleanRID, cur.State),
			)
		}
		next := cur
		next.TaskID = cleanTask
		next.State = StateSubmitted
		next.ErrorCode = ""
		next.UpdatedAt = time.Now().UTC()
		w.entries[cleanRID] = next
		if err := w.persistMutationLocked(next, healed); err != nil {
			w.entries[cleanRID] = cur
			return err
		}
		return nil
	})
}

// MarkFinished transitions a tracked entry into a final or uncertain state.
func (w *WAL) MarkFinished(requestID string, state State, result json.RawMessage, errCode string) error {
	cleanRID := strings.TrimSpace(requestID)
	if cleanRID == "" {
		return exitcode.InvalidArg("MarkFinished 需要非空的 requestID")
	}
	if !isFinishableTargetState(state) {
		return exitcode.InvalidArg(fmt.Sprintf("MarkFinished 不允许目标状态 %q", state))
	}
	if len(result) > 0 && !json.Valid(result) {
		return exitcode.InvalidArg("MarkFinished result 必须是合法 JSON")
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	return w.dir.WithWriteLock(func() error {
		healed, err := w.reloadLocked()
		if err != nil {
			return err
		}
		cur, ok := w.entries[cleanRID]
		if !ok {
			return exitcode.NotFoundErr("LEDGER_ENTRY_NOT_FOUND", fmt.Sprintf("WAL 账本中不存在 request_id=%q", cleanRID))
		}
		if isTerminalState(cur.State) {
			if cur.State == state && cur.ErrorCode == errCode {
				return nil
			}
			return exitcode.ConflictErr(
				"LEDGER_STATE_CONFLICT",
				fmt.Sprintf("request_id=%q 已处于终态 %q，拒绝改写为 %q", cleanRID, cur.State, state),
			)
		}
		next := cur
		next.State = state
		next.ErrorCode = strings.TrimSpace(errCode)
		if len(result) > 0 {
			next.Result = append(json.RawMessage(nil), result...)
		} else {
			next.Result = nil
		}
		next.UpdatedAt = time.Now().UTC()
		w.entries[cleanRID] = next
		if err := w.persistMutationLocked(next, healed); err != nil {
			w.entries[cleanRID] = cur
			return err
		}
		return nil
	})
}

// Lookup fetches the latest persisted record for requestID (linearizable across processes).
func (w *WAL) Lookup(requestID string) (*Entry, bool, error) {
	cleanRID := strings.TrimSpace(requestID)
	if cleanRID == "" {
		return nil, false, exitcode.InvalidArg("Lookup 需要非空的 requestID")
	}
	w.mu.Lock()
	defer w.mu.Unlock()

	if err := w.refreshForReadLocked(); err != nil {
		return nil, false, err
	}
	e, ok := w.entries[cleanRID]
	if !ok {
		return nil, false, nil
	}
	return cloneEntry(e), true, nil
}

// ListUncertain returns all entries currently in StateUncertain (filtered by actorID when non-empty).
func (w *WAL) ListUncertain(actorID string) ([]Entry, error) {
	cleanActor := strings.TrimSpace(actorID)
	w.mu.Lock()
	defer w.mu.Unlock()

	if err := w.refreshForReadLocked(); err != nil {
		return nil, err
	}
	var out []Entry
	for _, e := range w.entries {
		if e.State != StateUncertain {
			continue
		}
		if cleanActor != "" && e.ActorID != cleanActor {
			continue
		}
		out = append(out, *cloneEntry(e))
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.Before(out[j].UpdatedAt)
		}
		return out[i].RequestID < out[j].RequestID
	})
	return out, nil
}

// Compact atomically rewrites ledger.jsonl as a minimal deduplicated snapshot.
func (w *WAL) Compact() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.dir.WithWriteLock(func() error {
		if _, err := w.reloadLocked(); err != nil {
			return err
		}
		return w.writeSnapshotLocked()
	})
}

func (w *WAL) refreshForReadLocked() error {
	if _, err := os.Stat(w.ledgerPath()); err != nil {
		if os.IsNotExist(err) {
			w.entries = make(map[string]Entry)
			w.lineCount = 0
			return nil
		}
		return exitcode.ConfigErr("LEDGER_READ_FAILED", fmt.Sprintf("读取 WAL 账本失败: %v", err), err)
	}
	return w.dir.WithWriteLock(func() error {
		_, err := w.reloadLocked()
		return err
	})
}

func (w *WAL) reloadLocked() (bool, error) {
	raw, err := os.ReadFile(w.ledgerPath())
	if err != nil {
		if os.IsNotExist(err) {
			w.entries = make(map[string]Entry)
			w.lineCount = 0
			return false, nil
		}
		return false, exitcode.ConfigErr("LEDGER_READ_FAILED", fmt.Sprintf("读取 WAL 账本失败: %v", err), err)
	}
	entries, lines, truncatedTail, err := parseWALBytes(raw)
	if err != nil {
		return false, err
	}
	w.entries = entries
	w.lineCount = lines
	return truncatedTail, nil
}

func (w *WAL) persistMutationLocked(entry Entry, forceCompact bool) error {
	if forceCompact || w.shouldCompactLocked(w.lineCount+1) {
		return w.writeSnapshotLocked()
	}
	if err := w.dir.EnsureDir(); err != nil {
		return err
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return exitcode.InternalErr("序列化 WAL 记录失败", err)
	}
	raw = append(raw, '\n')

	f, err := os.OpenFile(w.ledgerPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return exitcode.ConfigErr("LEDGER_WRITE_FAILED", fmt.Sprintf("打开 WAL 账本失败: %v", err), err)
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		return exitcode.InternalErr("追加写入 WAL 账本失败", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return exitcode.InternalErr("WAL 账本落盘同步失败", err)
	}
	if err := f.Close(); err != nil {
		return exitcode.InternalErr("关闭 WAL 账本失败", err)
	}
	w.lineCount++
	return nil
}

func (w *WAL) shouldCompactLocked(nextLines int) bool {
	if nextLines < w.compactionMinLine {
		return false
	}
	return nextLines >= len(w.entries)*w.compactionRatio
}

func (w *WAL) writeSnapshotLocked() error {
	keys := make([]string, 0, len(w.entries))
	for k := range w.entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var buf bytes.Buffer
	for _, k := range keys {
		line, err := json.Marshal(w.entries[k])
		if err != nil {
			return exitcode.InternalErr("序列化 WAL 快照失败", err)
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	if err := w.dir.AtomicWrite(identity.LedgerFileName, buf.Bytes(), 0o644); err != nil {
		return err
	}
	w.lineCount = len(w.entries)
	return nil
}
