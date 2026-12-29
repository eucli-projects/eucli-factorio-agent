package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

// ServeStdio runs the newline-delimited JSON-RPC 2.0 MCP loop over stdin/stdout.
// Requests dispatch concurrently with a dedicated reserved lane for task_cancel and
// emergency_stop; stdout writes are mutex-serialized so frames never interleave.
// Diagnostics are strictly confined to errOut (never stdout).
func ServeStdio(ctx context.Context, srv *Server, r io.Reader, w io.Writer, errOut io.Writer) error {
	if srv == nil {
		return fmt.Errorf("ServeStdio requires non-nil Server")
	}
	reader := bufio.NewReaderSize(r, 64*1024)
	var writeMu sync.Mutex
	var wg sync.WaitGroup

	writeResp := func(resp JSONRPCResponse) {
		raw, err := json.Marshal(resp)
		if err != nil {
			if errOut != nil {
				_, _ = fmt.Fprintf(errOut, "efactorio-mcp: marshal response failed: %v\n", err)
			}
			return
		}
		raw = append(raw, '\n')
		writeMu.Lock()
		_, werr := w.Write(raw)
		writeMu.Unlock()
		if werr != nil && errOut != nil {
			_, _ = fmt.Fprintf(errOut, "efactorio-mcp: write stdout failed: %v\n", werr)
		}
	}

	for ctx.Err() == nil {
		line, oversized, readErr := readLineBounded(reader, DefaultStdioMaxLineBytes)
		if oversized {
			writeResp(makeRPCError(nil, JSONRPCParseError, "JSON-RPC frame exceeds maximum allowed line size", nil))
			if errors.Is(readErr, io.EOF) {
				break
			}
			continue
		}
		if len(line) > 0 {
			dispatchStdioLine(ctx, srv, line, &wg, writeResp)
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			wg.Wait()
			return readErr
		}
	}

	wg.Wait()
	return nil
}

func dispatchStdioLine(
	ctx context.Context,
	srv *Server,
	rawLine []byte,
	wg *sync.WaitGroup,
	writeResp func(JSONRPCResponse),
) {
	trimmed := bytes.TrimSpace(rawLine)
	if len(trimmed) == 0 {
		return
	}
	var req JSONRPCRequest
	if err := json.Unmarshal(trimmed, &req); err != nil {
		writeResp(makeRPCError(nil, JSONRPCParseError, fmt.Sprintf("parse JSON-RPC request: %v", err), nil))
		return
	}
	if !req.hasID() {
		srv.HandleNotification(ctx, req)
		return
	}
	if req.JSONRPC != JSONRPCVersion || req.Method == "" {
		writeResp(makeRPCError(req.ID, JSONRPCInvalidRequest, "invalid JSON-RPC 2.0 request", nil))
		return
	}

	// Priority requests (task_cancel, emergency_stop, ping, initialize, tools/list)
	// bypass both normalQueueSem and normalExecSem completely and run on cancelSem.
	if srv.IsPriorityRequest(req) {
		wg.Add(1)
		go func(r JSONRPCRequest) {
			defer wg.Done()
			releaseExec, err := srv.AcquireExecSlot(ctx, true)
			if err != nil {
				writeResp(makeRPCResult(r.ID, buildErrorToolResult(ToStructuredError(err))))
				return
			}
			defer releaseExec()
			writeResp(srv.HandleRequest(ctx, r))
		}(req)
		return
	}

	releaseQueue, saturated := srv.AdmitNormalQueue()
	if saturated {
		writeResp(srv.saturatedResponse(req))
		return
	}
	wg.Add(1)
	go func(r JSONRPCRequest, relQueue func()) {
		defer wg.Done()
		defer relQueue()
		releaseExec, err := srv.AcquireExecSlot(ctx, false)
		if err != nil {
			writeResp(makeRPCResult(r.ID, buildErrorToolResult(ToStructuredError(err))))
			return
		}
		defer releaseExec()
		writeResp(srv.HandleRequest(ctx, r))
	}(req, releaseQueue)
}

func readLineBounded(r *bufio.Reader, maxBytes int) ([]byte, bool, error) {
	var out []byte
	oversized := false
	for {
		chunk, err := r.ReadSlice('\n')
		if !oversized {
			if len(out)+len(chunk) > maxBytes {
				oversized = true
				out = nil
			} else {
				out = append(out, chunk...)
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return out, oversized, err
	}
}
