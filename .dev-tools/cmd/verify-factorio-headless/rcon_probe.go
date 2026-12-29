package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	rconTypeResponse   int32 = 0
	rconTypeExec       int32 = 2
	rconTypeAuthResp   int32 = 2
	rconTypeAuth       int32 = 3
	rconAuthFailedID   int32 = -1
	rconMinPacketLen         = 10
	rconMaxPacketLen         = 8 * 1024 * 1024
	rconAuthMaxFrames        = 8
	rconDialBudget           = 5 * time.Second
	rconExecBudget           = 15 * time.Second
	rconResponsePrefix       = "EUCLI_RPC:"
	rconCoordTolerance       = 0.15
	rconMinMovedDist         = 0.5
)

type rconProbePacket struct {
	id      int32
	pktType int32
	body    string
}

type rconProbeClient struct {
	conn        net.Conn
	multiPacket bool
	seq         atomic.Int32
}

type efaProbeResp struct {
	V     int             `json:"v"`
	RID   string          `json:"rid"`
	OK    bool            `json:"ok"`
	Tick  uint64          `json:"tick"`
	Data  json.RawMessage `json:"data"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Effect  string `json:"effect"`
	} `json:"error,omitempty"`
}

func dialRCONProbe(ctx context.Context, host string, port int, password string, multiPacket bool) (*rconProbeClient, error) {
	dialCtx, cancel := context.WithTimeout(ctx, rconDialBudget)
	defer cancel()

	var d net.Dialer
	conn, err := d.DialContext(dialCtx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	if deadline, ok := dialCtx.Deadline(); ok {
		if derr := conn.SetDeadline(deadline); derr != nil {
			_ = conn.Close()
			return nil, derr
		}
	}

	c := &rconProbeClient{conn: conn, multiPacket: multiPacket}
	c.seq.Store(100)
	if err := c.authenticate(password); err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return c, nil
}

func (c *rconProbeClient) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

func (c *rconProbeClient) nextID() int32 {
	return c.seq.Add(1)
}

func (c *rconProbeClient) authenticate(password string) error {
	authID := c.nextID()
	if err := writeRCONProbePacket(c.conn, rconProbePacket{id: authID, pktType: rconTypeAuth, body: password}); err != nil {
		return fmt.Errorf("write auth packet: %w", err)
	}
	for i := 0; i < rconAuthMaxFrames; i++ {
		pkt, err := readRCONProbePacket(c.conn)
		if err != nil {
			return fmt.Errorf("read auth response: %w", err)
		}
		if pkt.id == rconAuthFailedID {
			return fmt.Errorf("RCON authentication rejected")
		}
		if pkt.pktType == rconTypeAuthResp && pkt.id == authID {
			return nil
		}
		if pkt.pktType == rconTypeResponse && pkt.body == "" {
			continue
		}
		return fmt.Errorf("unexpected auth packet id=%d type=%d", pkt.id, pkt.pktType)
	}
	return fmt.Errorf("RCON auth exceeded max leading frames")
}

func (c *rconProbeClient) Exec(ctx context.Context, command string) (string, error) {
	execCtx, cancel := context.WithTimeout(ctx, rconExecBudget)
	defer cancel()
	if deadline, ok := execCtx.Deadline(); ok {
		if err := c.conn.SetDeadline(deadline); err != nil {
			return "", err
		}
	}
	defer func() { _ = c.conn.SetDeadline(time.Time{}) }()

	reqID := c.nextID()
	if err := writeRCONProbePacket(c.conn, rconProbePacket{id: reqID, pktType: rconTypeExec, body: command}); err != nil {
		return "", err
	}
	if !c.multiPacket {
		return c.readSingleResponse(reqID)
	}
	sentinelID := c.nextID()
	if err := writeRCONProbePacket(c.conn, rconProbePacket{id: sentinelID, pktType: rconTypeResponse, body: ""}); err != nil {
		return "", err
	}
	return c.readMultiResponse(reqID, sentinelID)
}

func (c *rconProbeClient) readSingleResponse(reqID int32) (string, error) {
	for {
		pkt, err := readRCONProbePacket(c.conn)
		if err != nil {
			return "", err
		}
		if pkt.id == reqID && pkt.pktType == rconTypeResponse {
			return pkt.body, nil
		}
	}
}

func (c *rconProbeClient) readMultiResponse(reqID, sentinelID int32) (string, error) {
	var sb strings.Builder
	for {
		pkt, err := readRCONProbePacket(c.conn)
		if err != nil {
			return "", err
		}
		if pkt.id == sentinelID {
			return sb.String(), nil
		}
		if pkt.id == reqID && pkt.pktType == rconTypeResponse {
			sb.WriteString(pkt.body)
		}
	}
}

func (c *rconProbeClient) ExecEFA(ctx context.Context, reqMap map[string]any) (efaProbeResp, error) {
	rid, _ := reqMap["rid"].(string)
	if rid == "" {
		rid = fmt.Sprintf("probe-%d", c.nextID())
		reqMap["rid"] = rid
	}
	if _, hasV := reqMap["v"]; !hasV {
		reqMap["v"] = 1
	}
	raw, err := json.Marshal(reqMap)
	if err != nil {
		return efaProbeResp{}, err
	}
	out, err := c.Exec(ctx, "/efa "+string(raw))
	if err != nil {
		return efaProbeResp{}, err
	}
	return parseEFAResponse(out, rid)
}

func (c *rconProbeClient) ExecLuaJSON(ctx context.Context, luaBody string, dst any) error {
	cmd := "/sc " + strings.TrimSpace(luaBody)
	out, err := c.Exec(ctx, cmd)
	if err != nil {
		return err
	}
	trimmed := strings.TrimSpace(out)
	lower := strings.ToLower(trimmed)
	// Factorio prints the first-time "/sc disables achievements" warning to server stdout
	// (leaving the RCON packet body empty) or in-band depending on server mode; repeat once.
	if trimmed == "" || strings.Contains(lower, "disable achievements") || strings.Contains(lower, "repeat the command") {
		out, err = c.Exec(ctx, cmd)
		if err != nil {
			return err
		}
		trimmed = strings.TrimSpace(out)
	}
	if trimmed == "" {
		return fmt.Errorf("/sc returned empty response after retry")
	}
	if err := json.Unmarshal([]byte(trimmed), dst); err != nil {
		return fmt.Errorf("parse /sc JSON (%q): %w", trimTail(trimmed, 400), err)
	}
	return nil
}

func parseEFAResponse(rawOutput, expectedRID string) (efaProbeResp, error) {
	marker := rconResponsePrefix + expectedRID + ":"
	norm := strings.ReplaceAll(rawOutput, "\r\n", "\n")
	for _, line := range strings.Split(norm, "\n") {
		idx := strings.Index(line, marker)
		if idx < 0 {
			continue
		}
		payload := strings.TrimSpace(line[idx+len(marker):])
		var resp efaProbeResp
		if err := json.Unmarshal([]byte(payload), &resp); err != nil {
			return efaProbeResp{}, fmt.Errorf("decode EUCLI_RPC JSON: %w", err)
		}
		return resp, nil
	}
	return efaProbeResp{}, fmt.Errorf("marker %q not found in RCON output: %s", marker, trimTail(rawOutput, 400))
}

func waitForRCONReady(ctx context.Context, host string, port int, password string, stepDelay time.Duration, srv *managedProcess) (*rconProbeClient, uint64, error) {
	var lastErr error
	for attempt := 1; ; attempt++ {
		if srv != nil {
			select {
			case <-srv.Done():
				return nil, 0, fmt.Errorf("Factorio 无头服提前退出: %w", srv.Err())
			default:
			}
		}
		if ctx.Err() != nil {
			return nil, 0, fmt.Errorf("等待 RCON 就绪超时 (lastErr=%w): %w", lastErr, ctx.Err())
		}
		client, err := dialRCONProbe(ctx, host, port, password, false)
		if err == nil {
			rid := fmt.Sprintf("ready-%d", attempt)
			resp, perr := client.ExecEFA(ctx, map[string]any{"v": 1, "rid": rid, "action": "ping"})
			if perr == nil && resp.OK {
				var pingData struct {
					Pong bool `json:"pong"`
				}
				if json.Unmarshal(resp.Data, &pingData) == nil && pingData.Pong {
					return client, resp.Tick, nil
				}
				perr = fmt.Errorf("ping pong=false: %s", string(resp.Data))
			}
			lastErr = perr
			_ = client.Close()
		} else {
			lastErr = err
		}
		if werr := waitCtxTimer(ctx, stepDelay); werr != nil {
			return nil, 0, fmt.Errorf("等待 RCON 就绪中断 (lastErr=%w): %w", lastErr, werr)
		}
	}
}

func writeRCONProbePacket(w io.Writer, pkt rconProbePacket) error {
	size := rconMinPacketLen + len(pkt.body)
	if size > rconMaxPacketLen {
		return fmt.Errorf("RCON packet too large: %d", size)
	}
	frame := make([]byte, 4+size)
	binary.LittleEndian.PutUint32(frame[0:4], uint32(size))
	binary.LittleEndian.PutUint32(frame[4:8], uint32(pkt.id))
	binary.LittleEndian.PutUint32(frame[8:12], uint32(pkt.pktType))
	copy(frame[12:12+len(pkt.body)], pkt.body)
	_, err := w.Write(frame)
	return err
}

func readRCONProbePacket(r io.Reader) (rconProbePacket, error) {
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return rconProbePacket{}, err
	}
	size := int(int32(binary.LittleEndian.Uint32(lenBuf[:])))
	if size < rconMinPacketLen || size > rconMaxPacketLen {
		return rconProbePacket{}, fmt.Errorf("invalid RCON frame size %d", size)
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return rconProbePacket{}, err
	}
	if payload[size-2] != 0 || payload[size-1] != 0 {
		return rconProbePacket{}, fmt.Errorf("invalid RCON packet trailer")
	}
	return rconProbePacket{
		id:      int32(binary.LittleEndian.Uint32(payload[0:4])),
		pktType: int32(binary.LittleEndian.Uint32(payload[4:8])),
		body:    string(payload[8 : size-2]),
	}, nil
}
