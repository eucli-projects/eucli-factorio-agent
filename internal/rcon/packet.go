package rcon

import (
	"encoding/binary"
	"fmt"
	"io"
	"strings"

	"eucli-factorio-agent/internal/protocol"
)

// Standard Valve / Factorio Source RCON wire constants.
const (
	PacketTypeResponseValue int32 = 0
	PacketTypeExecCommand   int32 = 2
	PacketTypeAuthResponse  int32 = 2
	PacketTypeAuth          int32 = 3
	AuthFailedID            int32 = -1

	MinPacketLength       = 10
	packetHeaderBytes     = 8 // 4-byte ID + 4-byte Type
	packetTrailerBytes    = 2 // two NUL terminator bytes
	maxAuthLeadingPackets = 8
)

// Packet represents a single decoded Source RCON binary frame.
type Packet struct {
	ID   int32
	Type int32
	Body string
}

// EncodePacket serializes a Packet into Valve/Factorio Source RCON binary wire framing:
// [int32 LE length][int32 LE id][int32 LE type][UTF-8 body][0x00 0x00].
func EncodePacket(pkt Packet, maxFrameBytes int) ([]byte, error) {
	limit := resolveFrameLimit(maxFrameBytes)
	if strings.IndexByte(pkt.Body, 0) >= 0 {
		return nil, wrapRPCError(&protocol.RPCError{
			Code:      protocol.ErrInvalidArgument,
			Message:   "RCON packet body must not contain embedded NUL bytes",
			Effect:    protocol.EffectNotHappened,
			Retriable: false,
		})
	}
	payloadSize := int64(MinPacketLength) + int64(len(pkt.Body))
	if payloadSize > int64(limit) {
		return nil, wrapRPCError(&protocol.RPCError{
			Code:      protocol.ErrInvalidArgument,
			Message:   fmt.Sprintf("RCON packet size %d exceeds max frame limit %d", payloadSize, limit),
			Effect:    protocol.EffectNotHappened,
			Retriable: false,
		})
	}

	frame := make([]byte, 4+int(payloadSize))
	binary.LittleEndian.PutUint32(frame[0:4], uint32(payloadSize))
	binary.LittleEndian.PutUint32(frame[4:8], uint32(pkt.ID))
	binary.LittleEndian.PutUint32(frame[8:12], uint32(pkt.Type))
	copy(frame[12:12+len(pkt.Body)], pkt.Body)
	// Final 2 bytes are already zeroed by make().
	return frame, nil
}

// WritePacket encodes and writes a full RCON frame to w.
func WritePacket(w io.Writer, pkt Packet, maxFrameBytes int) error {
	_, err := writePacketCount(w, pkt, maxFrameBytes)
	return err
}

func writePacketCount(w io.Writer, pkt Packet, maxFrameBytes int) (int, error) {
	frame, err := EncodePacket(pkt, maxFrameBytes)
	if err != nil {
		return 0, err
	}
	written := 0
	for written < len(frame) {
		n, werr := w.Write(frame[written:])
		written += n
		if werr != nil {
			return written, werr
		}
		if n == 0 {
			return written, io.ErrShortWrite
		}
	}
	return written, nil
}

// ReadPacket reads a single Source RCON frame using io.ReadFull to reassemble arbitrary TCP fragments.
// Supports Factorio native single-frame large payloads up to maxFrameBytes.
func ReadPacket(r io.Reader, maxFrameBytes int) (Packet, error) {
	limit := resolveFrameLimit(maxFrameBytes)
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return Packet{}, err
	}
	size := int(int32(binary.LittleEndian.Uint32(lenBuf[:])))
	if size < MinPacketLength || size > limit {
		return Packet{}, fmt.Errorf("invalid RCON packet length %d (allowed %d..%d)", size, MinPacketLength, limit)
	}

	payload := make([]byte, size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return Packet{}, err
	}
	if payload[size-2] != 0 || payload[size-1] != 0 {
		return Packet{}, fmt.Errorf("corrupt RCON packet trailer: expected 0x00 0x00, got 0x%02x 0x%02x", payload[size-2], payload[size-1])
	}

	return Packet{
		ID:   int32(binary.LittleEndian.Uint32(payload[0:4])),
		Type: int32(binary.LittleEndian.Uint32(payload[4:8])),
		Body: string(payload[packetHeaderBytes : size-packetTrailerBytes]),
	}, nil
}

// Authenticate executes the Source RCON authentication handshake over rw, cleanly skipping
// any standard leading empty SERVERDATA_RESPONSE_VALUE (TYPE=0) packet before TYPE=2 AUTH_RESPONSE.
func Authenticate(rw io.ReadWriter, password string, authID int32, maxFrameBytes int) error {
	if err := WritePacket(rw, Packet{ID: authID, Type: PacketTypeAuth, Body: password}, maxFrameBytes); err != nil {
		return fmt.Errorf("write RCON auth packet: %w", err)
	}

	for attempt := 0; attempt < maxAuthLeadingPackets; attempt++ {
		pkt, err := ReadPacket(rw, maxFrameBytes)
		if err != nil {
			return fmt.Errorf("read RCON auth response: %w", err)
		}
		if pkt.ID == AuthFailedID {
			return wrapRPCError(&protocol.RPCError{
				Code:      protocol.ErrUnauthorized,
				Message:   "RCON authentication failed (invalid password)",
				Effect:    protocol.EffectNotHappened,
				Retriable: false,
			})
		}
		if pkt.Type == PacketTypeAuthResponse && pkt.ID == authID {
			return nil
		}
		// Valve Source RCON servers often send an empty TYPE=0 packet prior to TYPE=2 AUTH_RESPONSE.
		if pkt.Type == PacketTypeResponseValue && pkt.Body == "" {
			continue
		}
		return wrapRPCError(&protocol.RPCError{
			Code:      protocol.ErrUnauthorized,
			Message:   fmt.Sprintf("unexpected RCON auth frame (id=%d type=%d)", pkt.ID, pkt.Type),
			Effect:    protocol.EffectNotHappened,
			Retriable: false,
		})
	}

	return wrapRPCError(&protocol.RPCError{
		Code:      protocol.ErrUnauthorized,
		Message:   "RCON authentication exceeded leading packet limit without auth response",
		Effect:    protocol.EffectNotHappened,
		Retriable: false,
	})
}

// ReadMultiPacketResponse accumulates consecutive TYPE=0 response packets matching reqID
// until a sentinel response packet matching sentinelID arrives.
func ReadMultiPacketResponse(r io.Reader, reqID, sentinelID int32, maxFrameBytes int) (string, error) {
	limit := resolveFrameLimit(maxFrameBytes)
	var sb strings.Builder
	for {
		pkt, err := ReadPacket(r, limit)
		if err != nil {
			return "", err
		}
		if pkt.ID == sentinelID {
			return sb.String(), nil
		}
		if pkt.ID != reqID || pkt.Type != PacketTypeResponseValue {
			continue
		}
		if sb.Len()+len(pkt.Body) > limit {
			return "", fmt.Errorf("reassembled multi-packet RCON response exceeds max frame limit %d", limit)
		}
		sb.WriteString(pkt.Body)
	}
}

func resolveFrameLimit(maxFrameBytes int) int {
	if maxFrameBytes <= 0 {
		return DefaultMaxFrameBytes
	}
	return maxFrameBytes
}

func wrapRPCError(rpcErr *protocol.RPCError) error {
	if rpcErr == nil {
		return nil
	}
	appErr := rpcErr.ToAppError()
	appErr.Cause = rpcErr
	return appErr
}

func invalidArgError(msg string) error {
	return wrapRPCError(&protocol.RPCError{
		Code:      protocol.ErrInvalidArgument,
		Message:   msg,
		Effect:    protocol.EffectNotHappened,
		Retriable: false,
	})
}
