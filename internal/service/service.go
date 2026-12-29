package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"eucli-factorio-agent/internal/calc"
	"eucli-factorio-agent/internal/datadir"
	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/ledger"
	"eucli-factorio-agent/internal/protocol"
	"eucli-factorio-agent/internal/rcon"
	"eucli-factorio-agent/internal/store"
)

const (
	// DefaultPollInterval controls task_status polling cadence during bounded waits.
	DefaultPollInterval = 250 * time.Millisecond
	// DefaultMaxWaitMs caps synchronous bounded wait inside Submit / WaitTask.
	DefaultMaxWaitMs = 30000
)

// Options configures a shared Service client consumed by both efactorio CLI and efactorio-mcp.
type Options struct {
	DataDir      datadir.Resolved
	ServerName   string
	ActorID      string
	Epoch        int64
	PollInterval time.Duration
	MaxWaitMs    int

	// Optional injected collaborators for deterministic unit tests.
	Transport  rcon.Transport
	Ledger     ledger.Store
	CalcEngine calc.Engine
}

// SubmitResult captures the outcome of a write/action submission with optional bounded wait.
type SubmitResult struct {
	RequestID  string                `json:"request_id"`
	TaskID     string                `json:"task_id,omitempty"`
	Completed  bool                  `json:"completed"`
	Duplicate  bool                  `json:"duplicate,omitempty"`
	Reconciled bool                  `json:"reconciled,omitempty"`
	Tick       uint64                `json:"tick,omitempty"`
	Receipt    *protocol.TaskReceipt `json:"receipt,omitempty"`
	Data       json.RawMessage       `json:"data,omitempty"`
}

// Client is the single shared runtime facade backing both the standalone CLI and standalone MCP server.
type Client struct {
	opts      Options
	server    string
	profile   store.ServerProfile
	transport rcon.Transport
	ownRCON   bool
	wal       ledger.Store

	mu       sync.Mutex
	lease    protocol.ActorLease
	calcEng  calc.Engine
	calcKey  string
	ridSeq   atomic.Uint64
	hbHandle *rcon.HeartbeatHandle
}

// Open resolves connection config (when Transport is nil), initializes the WAL ledger,
// and returns a shared Service Client.
func Open(opts Options) (*Client, error) {
	if opts.PollInterval <= 0 {
		opts.PollInterval = DefaultPollInterval
	}
	if opts.MaxWaitMs <= 0 {
		opts.MaxWaitMs = DefaultMaxWaitMs
	}

	c := &Client{
		opts: opts,
		lease: protocol.ActorLease{
			ActorID: strings.TrimSpace(opts.ActorID),
			Epoch:   opts.Epoch,
		},
		calcEng: opts.CalcEngine,
	}

	if opts.Ledger != nil {
		c.wal = opts.Ledger
	} else if strings.TrimSpace(opts.DataDir.Path) != "" {
		wal, err := ledger.NewWAL(opts.DataDir)
		if err != nil {
			return nil, err
		}
		c.wal = wal
	}

	if opts.Transport != nil {
		c.transport = opts.Transport
		return c, nil
	}
	if strings.TrimSpace(opts.DataDir.Path) == "" {
		return nil, exitcode.ConfigErr("DATA_DIR_REQUIRED", "初始化服务需要数据目录或显式注入传输层", nil)
	}
	st := store.New(opts.DataDir)
	cfg, err := st.Load()
	if err != nil {
		return nil, err
	}
	srvName, profile, err := cfg.ResolveServer(opts.ServerName)
	if err != nil {
		return nil, err
	}
	tr, err := rcon.NewClient(rconConfigFromProfile(profile))
	if err != nil {
		return nil, err
	}
	c.server = srvName
	c.profile = profile
	c.transport = tr
	c.ownRCON = true
	if c.lease.ActorID == "" && strings.TrimSpace(profile.DefaultActor) != "" {
		c.lease.ActorID = strings.TrimSpace(profile.DefaultActor)
	}
	return c, nil
}

// OpenOffline constructs a Service Client with only local config/ledger/calc access (no RCON needed).
func OpenOffline(dir datadir.Resolved, calcEng calc.Engine) (*Client, error) {
	var wal ledger.Store
	if strings.TrimSpace(dir.Path) != "" {
		w, err := ledger.NewWAL(dir)
		if err != nil {
			return nil, err
		}
		wal = w
	}
	return &Client{
		opts: Options{
			DataDir:      dir,
			PollInterval: DefaultPollInterval,
			MaxWaitMs:    DefaultMaxWaitMs,
		},
		wal:     wal,
		calcEng: calcEng,
	}, nil
}

// Close stops any active heartbeat loop and closes an owned RCON transport.
func (c *Client) Close() error {
	c.mu.Lock()
	hb := c.hbHandle
	c.hbHandle = nil
	c.mu.Unlock()
	if hb != nil {
		hb.Stop()
	}
	if c.ownRCON && c.transport != nil {
		return c.transport.Close()
	}
	return nil
}

// ServerName returns the resolved Factorio server profile name (empty if injected).
func (c *Client) ServerName() string {
	return c.server
}

// ActiveLease returns the current session actor_id and epoch fence.
func (c *Client) ActiveLease() protocol.ActorLease {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lease
}

// SetLease updates the session default actor_id and epoch fence.
func (c *Client) SetLease(actorID string, epoch int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lease = protocol.ActorLease{
		ActorID: strings.TrimSpace(actorID),
		Epoch:   epoch,
	}
}

// StartHeartbeat begins periodic actor heartbeats if the underlying transport supports them.
func (c *Client) StartHeartbeat(ctx context.Context, actorID string, epoch int64) error {
	rc, ok := c.transport.(*rcon.Client)
	if !ok {
		return nil
	}
	c.mu.Lock()
	prev := c.hbHandle
	c.hbHandle = nil
	c.mu.Unlock()
	if prev != nil {
		prev.Stop()
	}
	h, err := rc.StartHeartbeat(ctx, actorID, epoch)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.hbHandle = h
	c.mu.Unlock()
	return nil
}

// Ping verifies live RCON and mod responsiveness.
func (c *Client) Ping(ctx context.Context) (protocol.Response, error) {
	return c.Read(ctx, protocol.ActionPing, "", nil)
}

// Read executes a read-only mod query over the auxiliary read lane without touching the WAL.
func (c *Client) Read(ctx context.Context, action, actorID string, args map[string]any) (protocol.Response, error) {
	if c.transport == nil {
		return protocol.Response{}, exitcode.ConfigErr("NO_TRANSPORT", "当前离线模式未连接 Factorio RCON 服务器", nil)
	}
	lease := c.ActiveLease()
	if strings.TrimSpace(actorID) == "" {
		actorID = lease.ActorID
	}
	req := protocol.Request{
		Version: protocol.ProtocolVersion,
		RID:     c.nextRID("rd"),
		ActorID: actorID,
		Epoch:   lease.Epoch,
		Action:  action,
		Args:    args,
	}
	resp, err := c.transport.Read(ctx, req)
	if err != nil {
		return protocol.Response{}, err
	}
	if !resp.OK {
		return resp, rpcErrorOrInternal(resp.Error)
	}
	return resp, nil
}

// ClaimActor claims (or creates) an in-game character and records the fresh monotonic epoch lease.
func (c *Client) ClaimActor(ctx context.Context, actorID string, args map[string]any) (protocol.Response, error) {
	if c.transport == nil {
		return protocol.Response{}, exitcode.ConfigErr("NO_TRANSPORT", "未连接 Factorio RCON 服务器", nil)
	}
	merged := cloneArgs(args)
	if strings.TrimSpace(actorID) != "" {
		merged["actor_id"] = strings.TrimSpace(actorID)
	}
	req := protocol.Request{
		Version: protocol.ProtocolVersion,
		RID:     c.nextRID("claim"),
		ActorID: strings.TrimSpace(actorID),
		Action:  protocol.ActionActorClaim,
		Args:    merged,
	}
	resp, err := c.transport.Call(ctx, req)
	if err != nil {
		return protocol.Response{}, err
	}
	if !resp.OK {
		return resp, rpcErrorOrInternal(resp.Error)
	}
	var claimed struct {
		ActorID string `json:"actor_id"`
		Epoch   int64  `json:"epoch"`
	}
	if json.Unmarshal(resp.Data, &claimed) == nil && claimed.ActorID != "" && claimed.Epoch > 0 {
		c.SetLease(claimed.ActorID, claimed.Epoch)
	}
	return resp, nil
}

// ReleaseActor releases an actor lease (and optionally destroys the actor body).
func (c *Client) ReleaseActor(ctx context.Context, actorID string, epoch int64, destroy bool) (protocol.Response, error) {
	actorID, epoch = c.resolveActorEpoch(actorID, epoch)
	args := map[string]any{"destroy": destroy}
	res, err := c.Submit(ctx, protocol.Request{
		ActorID: actorID,
		Epoch:   epoch,
		Action:  protocol.ActionActorRelease,
		Args:    args,
	}, 0)
	if err != nil {
		return protocol.Response{}, err
	}
	return protocol.Response{
		Version: protocol.ProtocolVersion,
		RID:     res.RequestID,
		OK:      true,
		Tick:    res.Tick,
		Data:    res.Data,
	}, nil
}

// CancelTask cancels an actor's running task on the primary lane (never blocked by WaitTask on read lane).
func (c *Client) CancelTask(ctx context.Context, actorID string, epoch int64, reason string, cancelCrafting bool) (protocol.Response, error) {
	if c.transport == nil {
		return protocol.Response{}, exitcode.ConfigErr("NO_TRANSPORT", "未连接 Factorio RCON 服务器", nil)
	}
	actorID, epoch = c.resolveActorEpoch(actorID, epoch)
	args := map[string]any{
		"reason":          reason,
		"cancel_crafting": cancelCrafting,
	}
	req := protocol.Request{
		Version: protocol.ProtocolVersion,
		RID:     c.nextRID("cancel"),
		ActorID: actorID,
		Epoch:   epoch,
		Action:  protocol.ActionTaskCancel,
		Args:    args,
	}
	resp, err := c.transport.Call(ctx, req)
	if err != nil {
		return protocol.Response{}, err
	}
	if !resp.OK {
		return resp, rpcErrorOrInternal(resp.Error)
	}
	return resp, nil
}

// ResumeTask performs strictly read-only WAL reconciliation for a previously uncertain request_id.
func (c *Client) ResumeTask(ctx context.Context, requestID string) (ledger.ReconcileResult, error) {
	if c.wal == nil {
		return ledger.ReconcileResult{}, exitcode.ConfigErr("NO_LEDGER", "当前实例未配置 WAL 账本", nil)
	}
	if c.transport == nil {
		return ledger.ReconcileResult{}, exitcode.ConfigErr("NO_TRANSPORT", "未连接 Factorio RCON 服务器", nil)
	}
	return ledger.ReconcileAndPersist(ctx, c.wal, c.transport, requestID)
}

// ListUncertain returns all WAL entries awaiting reconciliation (optionally filtered by actorID).
func (c *Client) ListUncertain(actorID string) ([]ledger.Entry, error) {
	if c.wal == nil {
		return nil, nil
	}
	return c.wal.ListUncertain(actorID)
}

// LoadCalcEngine returns a cached or newly loaded Factorio 2.1 offline data engine.
func (c *Client) LoadCalcEngine(ctx context.Context, dataFile, factorioBin, modDir string, dumpTimeout time.Duration) (calc.Engine, error) {
	c.mu.Lock()
	if c.calcEng != nil && dataFile == "" && factorioBin == "" {
		eng := c.calcEng
		c.mu.Unlock()
		return eng, nil
	}
	key := dataFile + "|" + factorioBin + "|" + modDir
	if c.calcEng != nil && c.calcKey == key {
		eng := c.calcEng
		c.mu.Unlock()
		return eng, nil
	}
	c.mu.Unlock()

	var (
		eng calc.Engine
		err error
	)
	switch {
	case strings.TrimSpace(dataFile) != "":
		eng, err = calc.LoadFromFile(dataFile, calc.SourceInfo{Mode: "static"})
	case strings.TrimSpace(factorioBin) != "":
		cacheDir := ""
		if strings.TrimSpace(c.opts.DataDir.Path) != "" {
			cacheDir = filepath.Join(c.opts.DataDir.Path, "calc-cache")
		}
		eng, err = calc.DumpFromFactorio(ctx, factorioBin, modDir, cacheDir, dumpTimeout)
	default:
		return nil, exitcode.InvalidArg("离线算力需要显式提供 --data-file <data-raw-dump.json> 或 --factorio-bin <隔离无头路径>")
	}
	if err != nil {
		return nil, exitcode.SourceErr("CALC_LOAD_FAILED", err.Error(), err)
	}

	c.mu.Lock()
	c.calcEng = eng
	c.calcKey = key
	c.mu.Unlock()
	return eng, nil
}

func (c *Client) nextRID(prefix string) string {
	return fmt.Sprintf("svc-%s-%d-%d", prefix, time.Now().UnixNano(), c.ridSeq.Add(1))
}

func (c *Client) resolveActorEpoch(actorID string, epoch int64) (string, int64) {
	lease := c.ActiveLease()
	aid := strings.TrimSpace(actorID)
	if aid == "" {
		aid = lease.ActorID
	}
	ep := epoch
	if ep == 0 && aid == lease.ActorID {
		ep = lease.Epoch
	}
	return aid, ep
}

func rconConfigFromProfile(p store.ServerProfile) rcon.Config {
	cfg := rcon.Config{
		Host:        p.Host,
		Port:        p.RCONPort,
		Password:    p.RCONPassword,
		AllowRemote: p.AllowRemote,
	}
	if p.ConnectTimeoutMs > 0 {
		cfg.ConnectTimeout = time.Duration(p.ConnectTimeoutMs) * time.Millisecond
	}
	if p.RPCTimeoutMs > 0 {
		cfg.RPCTimeout = time.Duration(p.RPCTimeoutMs) * time.Millisecond
	}
	if p.IdleTimeoutMs > 0 {
		cfg.IdleTimeout = time.Duration(p.IdleTimeoutMs) * time.Millisecond
	}
	return cfg
}

func cloneArgs(args map[string]any) map[string]any {
	out := make(map[string]any, len(args))
	for k, v := range args {
		out[k] = v
	}
	return out
}

func rpcErrorOrInternal(rpcErr *protocol.RPCError) error {
	if rpcErr == nil {
		return exitcode.InternalErr("模组返回失败但缺少结构化错误信息", nil)
	}
	appErr := rpcErr.ToAppError()
	appErr.Cause = rpcErr
	return appErr
}

func isUncertainError(err error) bool {
	var rpcErr *protocol.RPCError
	if errors.As(err, &rpcErr) && rpcErr.Code == protocol.ErrUncertain {
		return true
	}
	var appErr *exitcode.AppError
	return errors.As(err, &appErr) && appErr.Code == protocol.ErrUncertain
}
