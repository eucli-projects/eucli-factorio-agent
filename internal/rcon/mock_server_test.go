package rcon

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"

	"eucli-factorio-agent/internal/identity"
	"eucli-factorio-agent/internal/protocol"
)

type mockBehavior struct {
	password          string
	sendAuthEmptyPre  bool
	rejectAuth        bool
	fragmentBytes     int // if > 0, split TCP writes into fragments of this size
	multiPacketChunk  int // if > 0, send response across multiple TYPE=0 packets then wait for sentinel
	consoleNoisePre   string
	consoleNoisePost  string
	injectStaleID     int32 // if != 0, inject an unsolicited packet with this ID before real reply
	dropAfterRecvOn   func(connIdx int, cmd string) bool
	onCommand         func(connIdx int, cmd string) (string, bool) // optional override; bool=handled
	downlinkThreshold int                                          // if > 0, responses with data > threshold use chunk_get
}

type mockRCONServer struct {
	ln       net.Listener
	addr     string
	host     string
	port     int
	behavior mockBehavior

	mu        sync.Mutex
	conns     map[net.Conn]struct{}
	connCount atomic.Int32
	commands  []string
	uploads   map[string]*mockUpload
	outbox    map[string][]string
	outSeq    int

	wg     sync.WaitGroup
	closed atomic.Bool
}

type mockUpload struct {
	total int
	parts map[int]string
}

func startMockRCONServer(b mockBehavior) (*mockRCONServer, error) {
	if b.password == "" {
		b.password = "test-rcon-pass"
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	tcpAddr := ln.Addr().(*net.TCPAddr)
	s := &mockRCONServer{
		ln:       ln,
		addr:     ln.Addr().String(),
		host:     tcpAddr.IP.String(),
		port:     tcpAddr.Port,
		behavior: b,
		conns:    make(map[net.Conn]struct{}),
		uploads:  make(map[string]*mockUpload),
		outbox:   make(map[string][]string),
	}
	s.wg.Add(1)
	go s.acceptLoop()
	return s, nil
}

func (s *mockRCONServer) Close() {
	if s.closed.Swap(true) {
		return
	}
	_ = s.ln.Close()
	s.mu.Lock()
	for c := range s.conns {
		_ = c.Close()
	}
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *mockRCONServer) ConnectionCount() int {
	return int(s.connCount.Load())
}

func (s *mockRCONServer) RecordedCommands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.commands))
	copy(out, s.commands)
	return out
}

func (s *mockRCONServer) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		idx := int(s.connCount.Add(1))
		s.mu.Lock()
		s.conns[conn] = struct{}{}
		s.mu.Unlock()

		s.wg.Add(1)
		go s.serveConn(conn, idx)
	}
}

func (s *mockRCONServer) serveConn(conn net.Conn, connIdx int) {
	defer func() {
		s.mu.Lock()
		delete(s.conns, conn)
		s.mu.Unlock()
		_ = conn.Close()
		s.wg.Done()
	}()

	// Step 1: Authenticate
	authPkt, err := mockReadPacket(conn)
	if err != nil {
		return
	}
	if authPkt.Type != PacketTypeAuth || s.behavior.rejectAuth || authPkt.Body != s.behavior.password {
		if s.behavior.sendAuthEmptyPre {
			_ = s.writeRawPacket(conn, Packet{ID: authPkt.ID, Type: PacketTypeResponseValue, Body: ""})
		}
		_ = s.writeRawPacket(conn, Packet{ID: AuthFailedID, Type: PacketTypeAuthResponse, Body: ""})
		return
	}
	if s.behavior.sendAuthEmptyPre {
		if err := s.writeRawPacket(conn, Packet{ID: authPkt.ID, Type: PacketTypeResponseValue, Body: ""}); err != nil {
			return
		}
	}
	if err := s.writeRawPacket(conn, Packet{ID: authPkt.ID, Type: PacketTypeAuthResponse, Body: ""}); err != nil {
		return
	}

	// Step 2: Command loop
	for {
		pkt, err := mockReadPacket(conn)
		if err != nil {
			return
		}
		if pkt.Type == PacketTypeResponseValue && pkt.Body == "" {
			// Multi-packet sentinel probe echo
			if err := s.writeRawPacket(conn, Packet{ID: pkt.ID, Type: PacketTypeResponseValue, Body: ""}); err != nil {
				return
			}
			continue
		}
		if pkt.Type != PacketTypeExecCommand {
			continue
		}

		s.mu.Lock()
		s.commands = append(s.commands, pkt.Body)
		s.mu.Unlock()

		if s.behavior.dropAfterRecvOn != nil && s.behavior.dropAfterRecvOn(connIdx, pkt.Body) {
			return // abruptly close connection after receiving command
		}

		reply := s.handleCommand(connIdx, pkt.Body)
		if s.behavior.injectStaleID != 0 {
			stale := fmt.Sprintf("%s%s:{\"v\":1,\"rid\":\"stale\",\"ok\":true,\"tick\":1}", identity.ResponsePrefix, "stale")
			if err := s.writeRawPacket(conn, Packet{ID: s.behavior.injectStaleID, Type: PacketTypeResponseValue, Body: stale}); err != nil {
				return
			}
		}

		if s.behavior.multiPacketChunk > 0 {
			parts := SplitUTF8(reply, s.behavior.multiPacketChunk)
			for _, part := range parts {
				if err := s.writeRawPacket(conn, Packet{ID: pkt.ID, Type: PacketTypeResponseValue, Body: part}); err != nil {
					return
				}
			}
		} else {
			if err := s.writeRawPacket(conn, Packet{ID: pkt.ID, Type: PacketTypeResponseValue, Body: reply}); err != nil {
				return
			}
		}
	}
}

func (s *mockRCONServer) handleCommand(connIdx int, cmd string) string {
	if s.behavior.onCommand != nil {
		if out, handled := s.behavior.onCommand(connIdx, cmd); handled {
			return s.decorate(out)
		}
	}
	prefix := "/" + identity.ModCommand + " "
	if !strings.HasPrefix(cmd, prefix) {
		return s.decorate("unknown raw command")
	}
	rawJSON := strings.TrimPrefix(cmd, prefix)
	return s.decorate(s.dispatchProtocolJSON(rawJSON))
}

func (s *mockRCONServer) decorate(framed string) string {
	var sb strings.Builder
	if s.behavior.consoleNoisePre != "" {
		sb.WriteString(s.behavior.consoleNoisePre)
		if !strings.HasSuffix(s.behavior.consoleNoisePre, "\n") {
			sb.WriteByte('\n')
		}
	}
	sb.WriteString(framed)
	if s.behavior.consoleNoisePost != "" {
		sb.WriteByte('\n')
		sb.WriteString(s.behavior.consoleNoisePost)
	}
	return sb.String()
}

func (s *mockRCONServer) dispatchProtocolJSON(rawJSON string) string {
	var req protocol.Request
	if err := json.Unmarshal([]byte(rawJSON), &req); err != nil {
		return frameResp(protocol.Response{
			Version: protocol.ProtocolVersion,
			OK:      false,
			Error:   &protocol.RPCError{Code: protocol.ErrInvalidArgument, Message: err.Error(), Effect: protocol.EffectNotHappened},
		})
	}
	switch req.Action {
	case protocol.ActionPing:
		return frameResp(okResp(req.RID, map[string]any{"pong": true}))
	case protocol.ActionHeartbeat:
		return frameResp(okResp(req.RID, map[string]any{"actor_id": req.ActorID, "epoch": req.Epoch, "alive": true}))
	case protocol.ActionChunkPut:
		return s.handleChunkPut(req)
	case protocol.ActionChunkCommit:
		return s.handleChunkCommit(req)
	case protocol.ActionChunkGet:
		return s.handleChunkGet(req)
	default:
		data := map[string]any{"echo_action": req.Action, "args": req.Args}
		rawData, _ := json.Marshal(data)
		if s.behavior.downlinkThreshold > 0 && len(rawData) > s.behavior.downlinkThreshold {
			return s.storeDownlinkChunks(req.RID, string(rawData))
		}
		return frameResp(protocol.Response{
			Version: protocol.ProtocolVersion,
			RID:     req.RID,
			OK:      true,
			Tick:    100,
			Data:    rawData,
		})
	}
}

func (s *mockRCONServer) handleChunkPut(req protocol.Request) string {
	cid, _ := req.Args["chunk_id"].(string)
	idxF, _ := req.Args["index"].(float64)
	totF, _ := req.Args["total"].(float64)
	data, _ := req.Args["data"].(string)
	idx, tot := int(idxF), int(totF)

	s.mu.Lock()
	up, ok := s.uploads[cid]
	if !ok {
		up = &mockUpload{total: tot, parts: make(map[int]string)}
		s.uploads[cid] = up
	}
	up.parts[idx] = data
	got := len(up.parts)
	s.mu.Unlock()
	return frameResp(okResp(req.RID, map[string]any{"chunk_id": cid, "got": got, "total": tot}))
}

func (s *mockRCONServer) handleChunkCommit(req protocol.Request) string {
	cid, _ := req.Args["chunk_id"].(string)
	s.mu.Lock()
	up, ok := s.uploads[cid]
	delete(s.uploads, cid)
	s.mu.Unlock()
	if !ok || len(up.parts) != up.total {
		return frameResp(protocol.Response{
			Version: protocol.ProtocolVersion,
			RID:     req.RID,
			OK:      false,
			Error:   &protocol.RPCError{Code: protocol.ErrInvalidArgument, Message: "incomplete upload", Effect: protocol.EffectNotHappened},
		})
	}
	var sb strings.Builder
	for i := 1; i <= up.total; i++ {
		sb.WriteString(up.parts[i])
	}
	return s.dispatchProtocolJSON(sb.String())
}

func (s *mockRCONServer) storeDownlinkChunks(rid, payload string) string {
	parts := SplitUTF8(payload, s.behavior.downlinkThreshold)
	s.mu.Lock()
	s.outSeq++
	cid := fmt.Sprintf("dl-%d", s.outSeq)
	s.outbox[cid] = parts
	s.mu.Unlock()
	return frameResp(okResp(rid, map[string]any{
		"chunk_id":    cid,
		"total":       len(parts),
		"total_bytes": len(payload),
	}))
}

func (s *mockRCONServer) handleChunkGet(req protocol.Request) string {
	cid, _ := req.Args["chunk_id"].(string)
	idxF, _ := req.Args["index"].(float64)
	idx := int(idxF)

	s.mu.Lock()
	parts, ok := s.outbox[cid]
	var chunk string
	if ok && idx >= 1 && idx <= len(parts) {
		chunk = parts[idx-1]
		if idx == len(parts) {
			delete(s.outbox, cid)
		}
	} else {
		ok = false
	}
	s.mu.Unlock()
	if !ok {
		return frameResp(protocol.Response{
			Version: protocol.ProtocolVersion,
			RID:     req.RID,
			OK:      false,
			Error:   &protocol.RPCError{Code: protocol.ErrInvalidArgument, Message: "chunk not found", Effect: protocol.EffectNotHappened},
		})
	}
	return frameResp(okResp(req.RID, map[string]any{
		"chunk_id": cid,
		"index":    idx,
		"total":    len(parts),
		"data":     chunk,
	}))
}

func (s *mockRCONServer) writeRawPacket(conn net.Conn, pkt Packet) error {
	raw, err := EncodePacket(pkt, DefaultMaxFrameBytes)
	if err != nil {
		return err
	}
	frag := s.behavior.fragmentBytes
	if frag <= 0 {
		_, err = conn.Write(raw)
		return err
	}
	for i := 0; i < len(raw); i += frag {
		end := i + frag
		if end > len(raw) {
			end = len(raw)
		}
		if _, err := conn.Write(raw[i:end]); err != nil {
			return err
		}
	}
	return nil
}

func mockReadPacket(r io.Reader) (Packet, error) {
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return Packet{}, err
	}
	size := int(int32(binary.LittleEndian.Uint32(lenBuf[:])))
	if size < MinPacketLength || size > DefaultMaxFrameBytes {
		return Packet{}, errors.New("mock invalid size")
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return Packet{}, err
	}
	return Packet{
		ID:   int32(binary.LittleEndian.Uint32(payload[0:4])),
		Type: int32(binary.LittleEndian.Uint32(payload[4:8])),
		Body: string(payload[8 : size-2]),
	}, nil
}

func okResp(rid string, data any) protocol.Response {
	raw, _ := json.Marshal(data)
	return protocol.Response{
		Version: protocol.ProtocolVersion,
		RID:     rid,
		OK:      true,
		Tick:    100,
		Data:    raw,
	}
}

func frameResp(resp protocol.Response) string {
	raw, _ := json.Marshal(resp)
	return identity.ResponsePrefix + resp.RID + ":" + string(raw)
}
