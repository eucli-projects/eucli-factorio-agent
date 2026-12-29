package main

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

func sampleBlueprintRaw() map[string]any {
	return map[string]any{
		"blueprint": map[string]any{
			"item":    "blueprint",
			"label":   "e2e-furnace",
			"version": 281479278886912,
			"entities": []any{
				map[string]any{
					"entity_number": 1,
					"name":          "stone-furnace",
					"position":      map[string]any{"x": 0, "y": 0},
				},
			},
		},
	}
}

func encodeSampleBlueprint() (string, error) {
	rawJSON, err := json.Marshal(sampleBlueprintRaw())
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write(rawJSON); err != nil {
		_ = zw.Close()
		return "", err
	}
	if err := zw.Close(); err != nil {
		return "", err
	}
	return "0" + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

type managedProcess struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error
}

func startManagedProcess(cmd *exec.Cmd) (*managedProcess, error) {
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	mp := &managedProcess{
		cmd:  cmd,
		done: make(chan struct{}),
	}
	go func() {
		mp.err = cmd.Wait()
		close(mp.done)
	}()
	return mp, nil
}

func (p *managedProcess) Done() <-chan struct{} {
	return p.done
}

func (p *managedProcess) Err() error {
	return p.err
}

// Stop terminates the child process gracefully and waits for exit; safe to call
// repeatedly or after Done() has already fired.
func (p *managedProcess) Stop() error {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	select {
	case <-p.done:
		return p.err
	default:
	}
	_ = p.cmd.Process.Signal(os.Interrupt)
	timer := time.NewTimer(processGraceWaitDelay)
	defer func() {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}()
	select {
	case <-p.done:
		return p.err
	case <-timer.C:
		_ = p.cmd.Process.Kill()
		<-p.done
		return p.err
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func copyDirRecursive(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}

func dirExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

// luaSlice unmarshals either a JSON array [...] or an empty Lua table {} produced by helpers.table_to_json.
type luaSlice[T any] []T

func (s *luaSlice[T]) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("{}")) {
		*s = nil
		return nil
	}
	var items []T
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return err
	}
	*s = items
	return nil
}

func trimTail(s string, maxChars int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxChars {
		return s
	}
	return "...(truncated)...\n" + s[len(s)-maxChars:]
}
