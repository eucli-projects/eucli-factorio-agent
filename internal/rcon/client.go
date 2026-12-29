package rcon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"eucli-factorio-agent/internal/protocol"
)

// Client implements Transport over a dual-lane persistent Factorio RCON connection pool:
// primary lane handles writes, control commands, and heartbeats; auxiliary readLane isolates
// read-only observations so large queries never block urgent task_cancel or heartbeats.
type Client struct {
	cfg      Config
	primary  *rconLane
	readLane *rconLane

	lifeCtx    context.Context
	lifeCancel context.CancelFunc
	closeOnce  sync.Once
	stateMu    sync.Mutex
	closed     bool
	ridSeq     atomic.Uint64
	wg         sync.WaitGroup
}

// NewClient validates Config (enforcing loopback-only unless AllowRemote is explicitly true)
// and constructs a dual-lane RCON Client with default tiered timeout budgets filled in.
func NewClient(cfg Config) (*Client, error) {
	normalized, err := normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}
	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	return &Client{
		cfg:        normalized,
		primary:    newRCONLane(normalized),
		readLane:   newRCONLane(normalized),
		lifeCtx:    lifeCtx,
		lifeCancel: lifeCancel,
	}, nil
}

func (c *Client) isClosed() bool {
	c.stateMu.Lock()
	closed := c.closed
	c.stateMu.Unlock()
	return closed
}

// Call sends a write or control RPC on the serialized primary lane.
// On post-send disconnect/timeout for mutating actions, Call returns protocol.ErrUncertain
// (effect="unknown") and never blindly replays the write.
func (c *Client) Call(ctx context.Context, req protocol.Request) (protocol.Response, error) {
	if c.isClosed() {
		return protocol.Response{}, clientClosedError()
	}
	prepared := c.prepareRequest(req, "call")
	allowRetry := isSafeRetryAction(prepared.Action)
	return c.executeOnLane(ctx, c.primary, prepared, allowRetry)
}

// Read sends a read-only RPC on the independent auxiliary read lane, reconnecting and
// retrying once with the same rid on transient disconnect.
func (c *Client) Read(ctx context.Context, req protocol.Request) (protocol.Response, error) {
	if c.isClosed() {
		return protocol.Response{}, clientClosedError()
	}
	prepared := c.prepareRequest(req, "read")
	return c.executeOnLane(ctx, c.readLane, prepared, true)
}

// Ping verifies live RCON and mod responsiveness via protocol.ActionPing.
func (c *Client) Ping(ctx context.Context) error {
	resp, err := c.Call(ctx, protocol.Request{
		Version: protocol.ProtocolVersion,
		RID:     c.nextRID("ping"),
		Action:  protocol.ActionPing,
	})
	if err != nil {
		return err
	}
	if !resp.OK {
		return modRejectedError("ping", resp.Error)
	}
	return nil
}

// Close shuts down active heartbeat loops and both persistent RCON lanes cleanly.
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		c.stateMu.Lock()
		c.closed = true
		c.stateMu.Unlock()
		c.lifeCancel()
		c.primary.close()
		c.readLane.close()
		c.wg.Wait()
	})
	return nil
}

func (c *Client) prepareRequest(req protocol.Request, prefix string) protocol.Request {
	if req.Version == 0 {
		req.Version = protocol.ProtocolVersion
	}
	if req.RID == "" {
		req.RID = c.nextRID(prefix)
	}
	return req
}

func (c *Client) nextRID(prefix string) string {
	return fmt.Sprintf("efa-%s-%d", prefix, c.ridSeq.Add(1))
}

func (c *Client) executeOnLane(
	ctx context.Context,
	lane *rconLane,
	req protocol.Request,
	allowPostSendRetry bool,
) (protocol.Response, error) {
	cmd, err := protocol.FormatCommand(req)
	if err != nil {
		return protocol.Response{}, invalidArgError(err.Error())
	}
	if len(cmd) > c.cfg.ChunkThreshold && !isChunkTransportAction(req.Action) {
		return c.sendChunkedRequest(ctx, lane, req, allowPostSendRetry)
	}
	resp, err := c.execSingleCommand(ctx, lane, req, allowPostSendRetry)
	if err != nil {
		return protocol.Response{}, err
	}
	return c.reassembleIfChunked(ctx, lane, req, resp)
}

func (c *Client) execSingleCommand(
	ctx context.Context,
	lane *rconLane,
	req protocol.Request,
	allowPostSendRetry bool,
) (protocol.Response, error) {
	cmd, err := protocol.FormatCommand(req)
	if err != nil {
		return protocol.Response{}, invalidArgError(err.Error())
	}

	res := lane.exec(ctx, cmd)
	if res.err != nil {
		canRetry := (!res.sent || allowPostSendRetry) && isRetryableTransportFailure(ctx, res.err)
		if !canRetry {
			return protocol.Response{}, classifyTransportError(ctx, req, res.sent, allowPostSendRetry, res.err)
		}
		res = lane.exec(ctx, cmd)
		if res.err != nil {
			return protocol.Response{}, classifyTransportError(ctx, req, res.sent, allowPostSendRetry, res.err)
		}
	}

	resp, err := protocol.ExtractResponse(res.body, req.RID)
	if err != nil {
		return protocol.Response{}, wrapRPCError(&protocol.RPCError{
			Code:      protocol.ErrInternal,
			Message:   fmt.Sprintf("extract framed mod response: %v", err),
			Effect:    protocol.EffectUnknown,
			Retriable: false,
			Details:   map[string]any{"rid": req.RID, "action": req.Action},
		})
	}
	return resp, nil
}

func isRetryableTransportFailure(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	if errors.Is(err, errLaneClosedSentinel) || isUnauthorizedError(err) {
		return false
	}
	var rpcErr *protocol.RPCError
	if errors.As(err, &rpcErr) && rpcErr.Code == protocol.ErrInvalidArgument {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return false
	}
	return true
}

func classifyTransportError(ctx context.Context, req protocol.Request, sent, allowPostSendRetry bool, err error) error {
	var rpcErr *protocol.RPCError
	if errors.As(err, &rpcErr) {
		return wrapRPCError(rpcErr)
	}
	if sent && !allowPostSendRetry {
		return wrapRPCError(&protocol.RPCError{
			Code:      protocol.ErrUncertain,
			Message:   fmt.Sprintf("connection interrupted after sending %q (rid=%s): %v", req.Action, req.RID, err),
			Effect:    protocol.EffectUnknown,
			Retriable: false,
			Details:   map[string]any{"rid": req.RID, "action": req.Action},
			Hint:      "reconcile via read-only task_status / ledger.Reconcile before retrying; do not replay write blindly",
		})
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) || isNetTimeout(err) {
		return wrapRPCError(&protocol.RPCError{
			Code:      protocol.ErrRCONTimeout,
			Message:   fmt.Sprintf("RCON request %q timed out: %v", req.Action, err),
			Effect:    protocol.EffectNotHappened,
			Retriable: true,
			Details:   map[string]any{"rid": req.RID, "action": req.Action},
		})
	}
	return wrapRPCError(&protocol.RPCError{
		Code:      protocol.ErrRCONUnreachable,
		Message:   fmt.Sprintf("RCON transport failed for %q: %v", req.Action, err),
		Effect:    protocol.EffectNotHappened,
		Retriable: true,
		Details:   map[string]any{"rid": req.RID, "action": req.Action},
	})
}

func isNetTimeout(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func isSafeRetryAction(action string) bool {
	switch action {
	case protocol.ActionPing,
		protocol.ActionVersion,
		protocol.ActionHeartbeat,
		protocol.ActionChunkPut,
		protocol.ActionChunkGet,
		protocol.ActionActorList,
		protocol.ActionActorStatus,
		protocol.ActionWorldOverview,
		protocol.ActionWorldObserve,
		protocol.ActionEntityInspect,
		protocol.ActionTaskStatus,
		protocol.ActionEventsSum:
		return true
	default:
		return false
	}
}

func clientClosedError() error {
	return wrapRPCError(&protocol.RPCError{
		Code:      protocol.ErrRCONUnreachable,
		Message:   "RCON client is closed",
		Effect:    protocol.EffectNotHappened,
		Retriable: false,
	})
}

func normalizeConfig(cfg Config) (Config, error) {
	cfg.Host = strings.TrimSpace(cfg.Host)
	if cfg.Host == "" {
		return Config{}, invalidArgError("RCON host must not be empty")
	}
	if !cfg.AllowRemote && !isLoopbackHost(cfg.Host) {
		return Config{}, invalidArgError(
			fmt.Sprintf("RCON host %q is non-loopback; set AllowRemote=true explicitly to connect to remote servers", cfg.Host),
		)
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		return Config{}, invalidArgError(fmt.Sprintf("RCON port %d is out of range (1..65535)", cfg.Port))
	}
	if cfg.Password == "" {
		return Config{}, invalidArgError("RCON password must not be empty")
	}
	if err := validateLimits(&cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func validateLimits(cfg *Config) error {
	if cfg.ConnectTimeout < 0 || cfg.RPCTimeout < 0 || cfg.IdleTimeout < 0 || cfg.HeartbeatPeriod < 0 {
		return invalidArgError("RCON timeout durations must not be negative")
	}
	if cfg.MaxFrameBytes < 0 || cfg.ChunkThreshold < 0 {
		return invalidArgError("RCON frame and chunk limits must not be negative")
	}
	if cfg.ConnectTimeout == 0 {
		cfg.ConnectTimeout = DefaultConnectTimeout
	}
	if cfg.RPCTimeout == 0 {
		cfg.RPCTimeout = DefaultRPCTimeout
	}
	if cfg.IdleTimeout == 0 {
		cfg.IdleTimeout = DefaultIdleTimeout
	}
	if cfg.HeartbeatPeriod == 0 {
		cfg.HeartbeatPeriod = DefaultHeartbeatPeriod
	}
	if cfg.MaxFrameBytes == 0 {
		cfg.MaxFrameBytes = DefaultMaxFrameBytes
	}
	if cfg.ChunkThreshold == 0 {
		cfg.ChunkThreshold = DefaultChunkThreshold
	}
	if cfg.MaxFrameBytes < MinPacketLength {
		return invalidArgError(fmt.Sprintf("MaxFrameBytes %d must be >= %d", cfg.MaxFrameBytes, MinPacketLength))
	}
	if cfg.ChunkThreshold < utf8.UTFMax {
		return invalidArgError(fmt.Sprintf("ChunkThreshold %d must be >= %d", cfg.ChunkThreshold, utf8.UTFMax))
	}
	return nil
}

func isLoopbackHost(host string) bool {
	trimmed := strings.TrimSpace(host)
	trimmed = strings.TrimPrefix(trimmed, "[")
	trimmed = strings.TrimSuffix(trimmed, "]")
	if strings.EqualFold(trimmed, "localhost") {
		return true
	}
	ip := net.ParseIP(trimmed)
	return ip != nil && ip.IsLoopback()
}
