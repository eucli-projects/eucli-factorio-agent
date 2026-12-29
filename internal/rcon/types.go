package rcon

import (
	"context"
	"time"

	"eucli-factorio-agent/internal/protocol"
)

// Default tiered timeout budgets (never hardcoded inline inside transport functions).
const (
	DefaultConnectTimeout  = 5 * time.Second
	DefaultRPCTimeout      = 15 * time.Second
	DefaultIdleTimeout     = 120 * time.Second
	DefaultHeartbeatPeriod = 2 * time.Second
	DefaultMaxFrameBytes   = 8 * 1024 * 1024
	DefaultChunkThreshold  = 48 * 1024
)

// Config defines connection, safety, and tiered timeout parameters for the RCON transport.
type Config struct {
	Host            string
	Port            int
	Password        string
	AllowRemote     bool
	MultiPacket     bool // optional standard Source RCON tail-sentinel multi-packet mode
	ConnectTimeout  time.Duration
	RPCTimeout      time.Duration
	IdleTimeout     time.Duration
	HeartbeatPeriod time.Duration
	MaxFrameBytes   int
	ChunkThreshold  int
}

// Transport abstracts the dual-lane persistent Factorio RCON client.
// Write/control RPCs run serialized on the primary lane; read-only queries can use the auxiliary lane
// so large observations never block urgent cancellations or heartbeats.
type Transport interface {
	Call(ctx context.Context, req protocol.Request) (protocol.Response, error)
	Read(ctx context.Context, req protocol.Request) (protocol.Response, error)
	Ping(ctx context.Context) error
	Close() error
}
