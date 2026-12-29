package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"time"

	"eucli-factorio-agent/internal/exitcode"
	"eucli-factorio-agent/internal/protocol"
)

const (
	nativeExplicitWaitBudget = 5 * time.Second
	nativeAutoWaitBudget     = 2 * time.Second
	nativePollStep           = 100 * time.Millisecond
	nativeFileStableWait     = 60 * time.Millisecond
)

var pngMagicHeader = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

func resolveConfinedSnapshotPath(baseDir, relPath string) (string, error) {
	trimmed := strings.TrimSpace(relPath)
	if trimmed == "" || strings.Contains(trimmed, "..") || strings.Contains(trimmed, "\\") || filepath.IsAbs(trimmed) {
		return "", exitcode.InvalidArg(fmt.Sprintf("非法原生截图相对路径 %q", relPath))
	}
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return "", exitcode.InvalidArg(fmt.Sprintf("无法解析 script_output_dir %q: %v", baseDir, err))
	}
	absTarget, err := filepath.Abs(filepath.Join(absBase, filepath.FromSlash(trimmed)))
	if err != nil {
		return "", exitcode.InvalidArg(fmt.Sprintf("无法解析截图文件路径: %v", err))
	}
	relCheck, err := filepath.Rel(absBase, absTarget)
	if err != nil || relCheck == "." || strings.HasPrefix(relCheck, "..") || filepath.IsAbs(relCheck) {
		return "", exitcode.InvalidArg(fmt.Sprintf("原生截图路径越界: %q", relPath))
	}
	return absTarget, nil
}

func waitForValidPNGFile(ctx context.Context, path string, waitBudget time.Duration) ([]byte, int, int, error) {
	deadline := time.Now().Add(waitBudget)
	for {
		if raw, w, h, ready := tryReadCompletePNG(ctx, path); ready {
			return raw, w, h, nil
		}
		if ctx.Err() != nil {
			return nil, 0, 0, ctx.Err()
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			return nil, 0, 0, nativeUnavailableErr(
				fmt.Sprintf("在 %s 内未检测到 Factorio 原生截图输出文件（无头服务端不包含图形渲染器）", waitBudget),
				"无头服务端不支持原生截图，请改用 mode=auto（自动回退俯视图）或 mode=schematic；若使用桌面图形客户端请确认 script_output_dir 路径正确",
			)
		}
		step := nativePollStep
		if rem < step {
			step = rem
		}
		if err := waitTimer(ctx, step); err != nil {
			return nil, 0, 0, err
		}
	}
}

func tryReadCompletePNG(ctx context.Context, path string) ([]byte, int, int, bool) {
	st1, err := os.Stat(path)
	if err != nil || st1.IsDir() || st1.Size() < int64(len(pngMagicHeader)) {
		return nil, 0, 0, false
	}
	if err := waitTimer(ctx, nativeFileStableWait); err != nil {
		return nil, 0, 0, false
	}
	st2, err := os.Stat(path)
	if err != nil || st2.Size() != st1.Size() {
		return nil, 0, 0, false
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) < len(pngMagicHeader) || !bytes.Equal(raw[:len(pngMagicHeader)], pngMagicHeader) {
		return nil, 0, 0, false
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, 0, 0, false
	}
	return raw, cfg.Width, cfg.Height, true
}

func waitTimer(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer func() {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func nativeUnavailableErr(msg, hint string) error {
	rpcErr := &protocol.RPCError{
		Code:      protocol.ErrNativeUnavailable,
		Message:   msg,
		Effect:    protocol.EffectNotHappened,
		Retriable: false,
		Hint:      hint,
	}
	return rpcErrorOrInternal(rpcErr)
}

func isNativeUnavailableErr(err error) bool {
	if err == nil {
		return false
	}
	var rpcErr *protocol.RPCError
	if errors.As(err, &rpcErr) && rpcErr.Code == protocol.ErrNativeUnavailable {
		return true
	}
	var appErr *exitcode.AppError
	return errors.As(err, &appErr) && appErr.Code == protocol.ErrNativeUnavailable
}
