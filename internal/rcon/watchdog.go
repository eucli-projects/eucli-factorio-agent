package rcon

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"eucli-factorio-agent/internal/protocol"
)

// HeartbeatStats reports observable counters from a running or stopped heartbeat watchdog.
type HeartbeatStats struct {
	SentCount uint64
	FailCount uint64
	LastError error
}

// HeartbeatHandle controls an active actor heartbeat goroutine and guarantees clean shutdown.
type HeartbeatHandle struct {
	cancel context.CancelFunc
	done   chan struct{}

	sentCount atomic.Uint64
	failCount atomic.Uint64
	errMu     sync.Mutex
	lastErr   error
}

// Stop cancels the heartbeat loop and blocks until the background goroutine has fully exited.
func (h *HeartbeatHandle) Stop() {
	if h == nil {
		return
	}
	h.cancel()
	<-h.done
}

// Done returns a channel closed once the heartbeat goroutine exits.
func (h *HeartbeatHandle) Done() <-chan struct{} {
	if h == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	return h.done
}

// Stats returns a point-in-time snapshot of heartbeat delivery counters and the latest error.
func (h *HeartbeatHandle) Stats() HeartbeatStats {
	if h == nil {
		return HeartbeatStats{}
	}
	h.errMu.Lock()
	last := h.lastErr
	h.errMu.Unlock()
	return HeartbeatStats{
		SentCount: h.sentCount.Load(),
		FailCount: h.failCount.Load(),
		LastError: last,
	}
}

func (h *HeartbeatHandle) recordResult(err error) {
	if err != nil {
		h.failCount.Add(1)
		h.errMu.Lock()
		h.lastErr = err
		h.errMu.Unlock()
		return
	}
	h.sentCount.Add(1)
}

// StartHeartbeat starts a ticker-driven heartbeat loop sending protocol.ActionHeartbeat
// every cfg.HeartbeatPeriod until ctx is cancelled, Stop() is called, or Client.Close() runs.
func (c *Client) StartHeartbeat(ctx context.Context, actorID string, epoch int64) (*HeartbeatHandle, error) {
	cleanActor := strings.TrimSpace(actorID)
	if cleanActor == "" {
		return nil, invalidArgError("heartbeat actorID must not be empty")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	c.stateMu.Lock()
	if c.closed {
		c.stateMu.Unlock()
		return nil, clientClosedError()
	}
	c.wg.Add(1)
	c.stateMu.Unlock()

	hbCtx, cancel := context.WithCancel(ctx)
	stopLifeBridge := context.AfterFunc(c.lifeCtx, cancel)

	handle := &HeartbeatHandle{
		cancel: cancel,
		done:   make(chan struct{}),
	}

	go func() {
		ticker := time.NewTicker(c.cfg.HeartbeatPeriod)
		defer func() {
			ticker.Stop()
			stopLifeBridge()
			cancel()
			close(handle.done)
			c.wg.Done()
		}()

		for {
			select {
			case <-hbCtx.Done():
				return
			case <-ticker.C:
				if hbCtx.Err() != nil {
					return
				}
				resp, err := c.Call(hbCtx, protocol.Request{
					Version: protocol.ProtocolVersion,
					RID:     c.nextRID("hb"),
					ActorID: cleanActor,
					Epoch:   epoch,
					Action:  protocol.ActionHeartbeat,
				})
				if err != nil {
					if hbCtx.Err() != nil {
						return
					}
					handle.recordResult(err)
					continue
				}
				if !resp.OK {
					handle.recordResult(modRejectedError("heartbeat", resp.Error))
					continue
				}
				handle.recordResult(nil)
			}
		}
	}()

	return handle, nil
}
