package rcon

import (
	"bytes"
	"encoding/binary"
	"io"
	"strings"
	"testing"
	"unicode/utf8"
)

type chunkedReader struct {
	data      []byte
	chunkSize int
	pos       int
}

func (c *chunkedReader) Read(p []byte) (int, error) {
	if c.pos >= len(c.data) {
		return 0, io.EOF
	}
	n := c.chunkSize
	if n > len(p) {
		n = len(p)
	}
	if c.pos+n > len(c.data) {
		n = len(c.data) - c.pos
	}
	copy(p[:n], c.data[c.pos:c.pos+n])
	c.pos += n
	return n, nil
}

func TestPacketRoundTripFragmentedUTF8(t *testing.T) {
	body := "铁板 / Нефтянка / 日本語 / 🐉🚀 factorio-2.1"
	want := Packet{ID: 42, Type: PacketTypeResponseValue, Body: body}

	wire, err := EncodePacket(want, DefaultMaxFrameBytes)
	if err != nil {
		t.Fatalf("EncodePacket failed: %v", err)
	}

	// Read in 3-byte fragments so multi-byte UTF-8 runes and 4-byte headers are split across reads.
	got, err := ReadPacket(&chunkedReader{data: wire, chunkSize: 3}, DefaultMaxFrameBytes)
	if err != nil {
		t.Fatalf("ReadPacket failed on 3-byte fragments: %v", err)
	}
	if got != want {
		t.Fatalf("packet mismatch:\ngot:  %+v\nwant: %+v", got, want)
	}
}

func TestPacketLargeSingleFrameFactorio(t *testing.T) {
	// Factorio exceeds standard Valve 4096-byte single-packet limit natively.
	largeBody := strings.Repeat("铁矿-iron-ore-1234567890-", 12000) // > 300 KiB
	want := Packet{ID: 7, Type: PacketTypeResponseValue, Body: largeBody}

	wire, err := EncodePacket(want, DefaultMaxFrameBytes)
	if err != nil {
		t.Fatalf("EncodePacket large frame failed: %v", err)
	}
	got, err := ReadPacket(bytes.NewReader(wire), DefaultMaxFrameBytes)
	if err != nil {
		t.Fatalf("ReadPacket large frame failed: %v", err)
	}
	if got.Body != want.Body || got.ID != want.ID || got.Type != want.Type {
		t.Fatalf("large frame mismatch: len(got)=%d len(want)=%d", len(got.Body), len(want.Body))
	}
}

func TestPacketValidationRejectsBadFrames(t *testing.T) {
	// 1. Frame length < 10 must be rejected.
	var tiny [4]byte
	binary.LittleEndian.PutUint32(tiny[:], 5)
	if _, err := ReadPacket(bytes.NewReader(tiny[:]), DefaultMaxFrameBytes); err == nil {
		t.Fatal("expected error for frame length < 10")
	}

	// 2. Frame length exceeding maxFrameBytes must be rejected.
	big, err := EncodePacket(Packet{ID: 1, Type: 0, Body: strings.Repeat("a", 200)}, DefaultMaxFrameBytes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPacket(bytes.NewReader(big), 64); err == nil {
		t.Fatal("expected error when frame exceeds maxFrameBytes")
	}

	// 3. EncodePacket rejects oversized payload and embedded NUL bytes.
	if _, err := EncodePacket(Packet{ID: 1, Type: 2, Body: strings.Repeat("x", 100)}, 50); err == nil {
		t.Fatal("expected error when encoding payload over maxFrameBytes")
	}
	if _, err := EncodePacket(Packet{ID: 1, Type: 2, Body: "bad\x00body"}, DefaultMaxFrameBytes); err == nil {
		t.Fatal("expected error for embedded NUL byte in body")
	}

	// 4. Corrupt trailing NUL bytes must be rejected.
	corrupt, err := EncodePacket(Packet{ID: 3, Type: 0, Body: "hello"}, DefaultMaxFrameBytes)
	if err != nil {
		t.Fatal(err)
	}
	corrupt[len(corrupt)-1] = 0xFF
	if _, err := ReadPacket(bytes.NewReader(corrupt), DefaultMaxFrameBytes); err == nil {
		t.Fatal("expected error for non-zero trailing NUL terminator")
	}
}

func TestAuthenticateHandlesLeadingEmptyType0Packet(t *testing.T) {
	var serverToClient bytes.Buffer
	p1, _ := EncodePacket(Packet{ID: 10, Type: PacketTypeResponseValue, Body: ""}, DefaultMaxFrameBytes)
	p2, _ := EncodePacket(Packet{ID: 10, Type: PacketTypeAuthResponse, Body: ""}, DefaultMaxFrameBytes)
	serverToClient.Write(p1)
	serverToClient.Write(p2)

	var clientToServer bytes.Buffer
	rw := struct {
		io.Reader
		io.Writer
	}{&serverToClient, &clientToServer}

	if err := Authenticate(rw, "test-rcon-pass", 10, DefaultMaxFrameBytes); err != nil {
		t.Fatalf("Authenticate failed with leading empty TYPE=0 packet: %v", err)
	}

	sent, err := ReadPacket(&clientToServer, DefaultMaxFrameBytes)
	if err != nil {
		t.Fatalf("failed reading sent auth packet: %v", err)
	}
	if sent.ID != 10 || sent.Type != PacketTypeAuth || sent.Body != "test-rcon-pass" {
		t.Fatalf("unexpected auth packet sent: %+v", sent)
	}
}

func TestAuthenticateRejectsAuthFailedID(t *testing.T) {
	var serverToClient bytes.Buffer
	p1, _ := EncodePacket(Packet{ID: 10, Type: PacketTypeResponseValue, Body: ""}, DefaultMaxFrameBytes)
	p2, _ := EncodePacket(Packet{ID: AuthFailedID, Type: PacketTypeAuthResponse, Body: ""}, DefaultMaxFrameBytes)
	serverToClient.Write(p1)
	serverToClient.Write(p2)

	var clientToServer bytes.Buffer
	rw := struct {
		io.Reader
		io.Writer
	}{&serverToClient, &clientToServer}

	if err := Authenticate(rw, "wrong-pass", 10, DefaultMaxFrameBytes); err == nil {
		t.Fatal("expected error on AuthFailedID (-1)")
	}
}

func TestReadMultiPacketResponseSentinel(t *testing.T) {
	var buf bytes.Buffer
	for _, pkt := range []Packet{
		{ID: 100, Type: PacketTypeResponseValue, Body: "part-1-中文"},
		{ID: 100, Type: PacketTypeResponseValue, Body: "-part-2-🚀"},
		{ID: 101, Type: PacketTypeResponseValue, Body: ""}, // sentinel echo
	} {
		raw, err := EncodePacket(pkt, DefaultMaxFrameBytes)
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(raw)
	}

	got, err := ReadMultiPacketResponse(&buf, 100, 101, DefaultMaxFrameBytes)
	if err != nil {
		t.Fatalf("ReadMultiPacketResponse failed: %v", err)
	}
	want := "part-1-中文-part-2-🚀"
	if got != want {
		t.Fatalf("multi-packet mismatch: got %q want %q", got, want)
	}
}

func TestSplitUTF8PreservesMultiByteBoundaries(t *testing.T) {
	samples := []string{
		"",
		"ascii-only-text",
		"中文测试🐉🚀混合ABC日本语Кириллица",
		strings.Repeat("龙", 50),
		strings.Repeat("🚀", 30),
	}
	for _, sample := range samples {
		for _, limit := range []int{4, 5, 7, 13, 32} {
			chunks := SplitUTF8(sample, limit)
			for i, c := range chunks {
				if !utf8.ValidString(c) {
					t.Fatalf("chunk %d invalid UTF-8 for limit=%d: %x", i, limit, []byte(c))
				}
				if len(c) > limit {
					t.Fatalf("chunk %d len=%d exceeds limit=%d", i, len(c), limit)
				}
				if sample != "" && len(c) == 0 {
					t.Fatalf("unexpected empty chunk %d for non-empty input", i)
				}
			}
			if got := strings.Join(chunks, ""); got != sample {
				t.Fatalf("reassembled mismatch for limit=%d: got %q want %q", limit, got, sample)
			}
		}
	}
}
