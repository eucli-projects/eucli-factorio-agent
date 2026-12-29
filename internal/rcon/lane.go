package rcon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"eucli-factorio-agent/internal/protocol"
)

var (
	errLaneClosedSentinel = errors.New("rcon lane closed")
	errIdleDisconnected   = errors.New("rcon lane closed after idle timeout")
)

type pendingOutcome struct {
	body string
	err  error
}

type pendingCall struct {
	reqID      int32
	sentinelID int32
	buf        strings.Builder
	maxBytes   int
	ch         chan pendingOutcome
}

type laneExecResult struct {
	body string
	sent bool
	err  error
}

// rconLane manages one persistent serialized RCON TCP connection with Packet ID map dispatch
// and an idle timer that pauses while any RPC is in flight.
type rconLane struct {
	cfg      Config
	queueSem chan struct{}
	closeCh  chan struct{}

	mu            sync.Mutex
	conn          net.Conn
	connGen       uint64
	inFlight      int
	idleTimer     *time.Timer
	pending       map[int32]*pendingCall
	sentinelToReq map[int32]int32
	closed        bool

	nextID atomic.Int32
	wg     sync.WaitGroup
}

func newRCONLane(cfg Config) *rconLane {
	l := &rconLane{
		cfg:           cfg,
		queueSem:      make(chan struct{}, 1),
		closeCh:       make(chan struct{}),
		pending:       make(map[int32]*pendingCall),
		sentinelToReq: make(map[int32]int32),
	}
	l.nextID.Store(10)
	return l
}

func (l *rconLane) allocID() int32 {
	for {
		id := l.nextID.Add(1)
		if id > 0 {
			return id
		}
		l.nextID.CompareAndSwap(id, 10)
	}
}

func (l *rconLane) close() {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	l.closed = true
	close(l.closeCh)
	if l.idleTimer != nil {
		l.idleTimer.Stop()
		l.idleTimer = nil
	}
	l.closeConnLocked(errLaneClosedSentinel)
	l.mu.Unlock()

	l.wg.Wait()
}

func (l *rconLane) exec(ctx context.Context, command string) laneExecResult {
	if err := l.acquireQueue(ctx); err != nil {
		return laneExecResult{sent: false, err: err}
	}
	defer func() { <-l.queueSem }()

	if err := l.beginCall(); err != nil {
		return laneExecResult{sent: false, err: err}
	}
	defer l.endCall()

	conn, gen, err := l.ensureConnected(ctx)
	if err != nil {
		return laneExecResult{sent: false, err: err}
	}

	rpcCtx, cancel := context.WithTimeout(ctx, l.cfg.RPCTimeout)
	defer cancel()

	reqID := l.allocID()
	var sentinelID int32
	if l.cfg.MultiPacket {
		sentinelID = l.allocID()
	}

	call, err := l.registerPending(conn, gen, reqID, sentinelID)
	if err != nil {
		return laneExecResult{sent: false, err: err}
	}

	sent, writeErr := l.writeCommandPackets(rpcCtx, conn, reqID, sentinelID, command)
	if writeErr != nil {
		l.removePending(reqID, sentinelID)
		l.dropConnIfGen(gen, writeErr)
		return laneExecResult{sent: sent, err: writeErr}
	}

	return l.awaitOutcome(rpcCtx, call, reqID, sentinelID)
}

func (l *rconLane) acquireQueue(ctx context.Context) error {
	select {
	case <-l.closeCh:
		return errLaneClosedSentinel
	default:
	}
	select {
	case l.queueSem <- struct{}{}:
		return nil
	case <-l.closeCh:
		return errLaneClosedSentinel
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *rconLane) beginCall() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return errLaneClosedSentinel
	}
	l.inFlight++
	if l.idleTimer != nil {
		l.idleTimer.Stop()
		l.idleTimer = nil
	}
	return nil
}

func (l *rconLane) endCall() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.inFlight > 0 {
		l.inFlight--
	}
	if l.inFlight == 0 && l.conn != nil && !l.closed && l.cfg.IdleTimeout > 0 {
		gen := l.connGen
		l.idleTimer = time.AfterFunc(l.cfg.IdleTimeout, func() {
			l.onIdleTimeout(gen)
		})
	}
}

func (l *rconLane) onIdleTimeout(gen uint64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.inFlight > 0 || l.conn == nil || l.connGen != gen {
		return
	}
	l.idleTimer = nil
	l.closeConnLocked(errIdleDisconnected)
}

func (l *rconLane) ensureConnected(ctx context.Context) (net.Conn, uint64, error) {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil, 0, errLaneClosedSentinel
	}
	if l.conn != nil {
		c, g := l.conn, l.connGen
		l.mu.Unlock()
		return c, g, nil
	}
	l.mu.Unlock()

	conn, err := l.dialAndAuth(ctx)
	if err != nil {
		return nil, 0, err
	}

	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		_ = conn.Close()
		return nil, 0, errLaneClosedSentinel
	}
	l.conn = conn
	l.connGen++
	gen := l.connGen
	l.wg.Add(1)
	go l.readLoop(conn, gen)
	l.mu.Unlock()

	return conn, gen, nil
}

func (l *rconLane) dialAndAuth(ctx context.Context) (net.Conn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, l.cfg.ConnectTimeout)
	defer cancel()

	addr := net.JoinHostPort(l.cfg.Host, strconv.Itoa(l.cfg.Port))
	var dialer net.Dialer
	conn, err := dialer.DialContext(dialCtx, "tcp", addr)
	if err != nil {
		return nil, err
	}

	if deadline, ok := dialCtx.Deadline(); ok {
		if derr := conn.SetDeadline(deadline); derr != nil {
			_ = conn.Close()
			return nil, derr
		}
	}

	authID := l.allocID()
	if err := Authenticate(conn, l.cfg.Password, authID, l.cfg.MaxFrameBytes); err != nil {
		_ = conn.Close()
		return nil, err
	}

	if err := conn.SetDeadline(time.Time{}); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func (l *rconLane) registerPending(conn net.Conn, gen uint64, reqID, sentinelID int32) (*pendingCall, error) {
	call := &pendingCall{
		reqID:      reqID,
		sentinelID: sentinelID,
		maxBytes:   l.cfg.MaxFrameBytes,
		ch:         make(chan pendingOutcome, 1),
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil, errLaneClosedSentinel
	}
	if l.conn != conn || l.connGen != gen {
		return nil, errors.New("rcon connection reset before send")
	}
	l.pending[reqID] = call
	if sentinelID != 0 {
		l.sentinelToReq[sentinelID] = reqID
	}
	return call, nil
}

func (l *rconLane) removePending(reqID, sentinelID int32) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.pending, reqID)
	if sentinelID != 0 {
		delete(l.sentinelToReq, sentinelID)
	}
}

func (l *rconLane) writeCommandPackets(rpcCtx context.Context, conn net.Conn, reqID, sentinelID int32, command string) (bool, error) {
	if deadline, ok := rpcCtx.Deadline(); ok {
		if err := conn.SetWriteDeadline(deadline); err != nil {
			return false, err
		}
	}
	written, err := writePacketCount(conn, Packet{
		ID:   reqID,
		Type: PacketTypeExecCommand,
		Body: command,
	}, l.cfg.MaxFrameBytes)
	sent := written > 0
	if err != nil {
		return sent, err
	}
	if sentinelID != 0 {
		if _, serr := writePacketCount(conn, Packet{
			ID:   sentinelID,
			Type: PacketTypeResponseValue,
			Body: "",
		}, l.cfg.MaxFrameBytes); serr != nil {
			return true, serr
		}
	}
	_ = conn.SetWriteDeadline(time.Time{})
	return true, nil
}

func (l *rconLane) awaitOutcome(rpcCtx context.Context, call *pendingCall, reqID, sentinelID int32) laneExecResult {
	select {
	case out := <-call.ch:
		return laneExecResult{body: out.body, sent: true, err: out.err}
	case <-rpcCtx.Done():
		l.removePending(reqID, sentinelID)
		return laneExecResult{sent: true, err: rpcCtx.Err()}
	case <-l.closeCh:
		l.removePending(reqID, sentinelID)
		return laneExecResult{sent: true, err: errLaneClosedSentinel}
	}
}

func (l *rconLane) readLoop(conn net.Conn, gen uint64) {
	defer l.wg.Done()
	for {
		pkt, err := ReadPacket(conn, l.cfg.MaxFrameBytes)
		if err != nil {
			l.dropConnIfGen(gen, err)
			return
		}
		l.dispatchPacket(pkt)
	}
}

func (l *rconLane) dispatchPacket(pkt Packet) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.cfg.MultiPacket {
		l.dispatchMultiPacketLocked(pkt)
		return
	}
	call, ok := l.pending[pkt.ID]
	if !ok || pkt.Type != PacketTypeResponseValue {
		// Unsolicited, stale, or mismatched packet IDs are safely discarded (never FIFO shift).
		return
	}
	delete(l.pending, pkt.ID)
	call.ch <- pendingOutcome{body: pkt.Body}
}

func (l *rconLane) dispatchMultiPacketLocked(pkt Packet) {
	if reqID, isSentinel := l.sentinelToReq[pkt.ID]; isSentinel {
		delete(l.sentinelToReq, pkt.ID)
		if call, ok := l.pending[reqID]; ok {
			delete(l.pending, reqID)
			call.ch <- pendingOutcome{body: call.buf.String()}
		}
		return
	}
	call, ok := l.pending[pkt.ID]
	if !ok || pkt.Type != PacketTypeResponseValue {
		return
	}
	if call.buf.Len()+len(pkt.Body) > call.maxBytes {
		delete(l.pending, pkt.ID)
		delete(l.sentinelToReq, call.sentinelID)
		call.ch <- pendingOutcome{
			err: fmt.Errorf("multi-packet response exceeds max frame limit %d", call.maxBytes),
		}
		return
	}
	call.buf.WriteString(pkt.Body)
}

func (l *rconLane) dropConnIfGen(gen uint64, reason error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.connGen != gen {
		return
	}
	l.closeConnLocked(reason)
}

func (l *rconLane) closeConnLocked(reason error) {
	if l.conn != nil {
		_ = l.conn.Close()
		l.conn = nil
	}
	for id, call := range l.pending {
		delete(l.pending, id)
		call.ch <- pendingOutcome{err: reason}
	}
	clear(l.sentinelToReq)
}

func isUnauthorizedError(err error) bool {
	var rpcErr *protocol.RPCError
	return errors.As(err, &rpcErr) && rpcErr.Code == protocol.ErrUnauthorized
}
