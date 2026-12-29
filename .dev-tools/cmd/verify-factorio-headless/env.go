package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

const (
	minDumpSizeBytes      = 100 * 1024
	ephemeralPassBytes    = 16
	processGraceWaitDelay = 3 * time.Second
)

type modListFile struct {
	Mods []modListEntry `json:"mods"`
}

type modListEntry struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}

type serverSettingsVisibility struct {
	Public bool `json:"public"`
	LAN    bool `json:"lan"`
}

type serverSettingsFile struct {
	Name                    string                   `json:"name"`
	Visibility              serverSettingsVisibility `json:"visibility"`
	RequireUserVerification bool                     `json:"require_user_verification"`
	AutoPause               bool                     `json:"auto_pause"`
	AutosaveInterval        int                      `json:"autosave_interval"`
	AllowCommands           string                   `json:"allow_commands"`
}

type isolatedEnv struct {
	workDir      string
	binPath      string
	readDataDir  string
	writeDataDir string
	modsDir      string
	configPath   string
	hasSpaceAge  bool
}

func (e *isolatedEnv) cleanup() {
	if e != nil && e.workDir != "" {
		_ = os.RemoveAll(e.workDir)
	}
}

func prepareIsolatedEnv(absRoot, binPath, prefix string) (*isolatedEnv, error) {
	absBin, err := filepath.Abs(binPath)
	if err != nil {
		return nil, fmt.Errorf("解析 Factorio 路径失败: %w", err)
	}
	if _, err := os.Stat(absBin); err != nil {
		return nil, fmt.Errorf("Factorio 可执行文件不存在 (%s): %w", absBin, err)
	}

	readDataDir, err := resolveReadDataDir(absBin)
	if err != nil {
		return nil, err
	}

	workDir, err := os.MkdirTemp("", prefix)
	if err != nil {
		return nil, fmt.Errorf("创建隔离工作目录失败: %w", err)
	}

	env := &isolatedEnv{
		workDir:      workDir,
		binPath:      absBin,
		readDataDir:  readDataDir,
		writeDataDir: filepath.Join(workDir, "write-data"),
		modsDir:      filepath.Join(workDir, "mods"),
		configPath:   filepath.Join(workDir, "config.ini"),
		hasSpaceAge:  dirExists(filepath.Join(readDataDir, "space-age")),
	}
	if err := os.MkdirAll(env.writeDataDir, 0o755); err != nil {
		env.cleanup()
		return nil, err
	}
	if err := os.MkdirAll(env.modsDir, 0o755); err != nil {
		env.cleanup()
		return nil, err
	}
	if err := writeIsolatedConfigINI(env.configPath, env.readDataDir, env.writeDataDir); err != nil {
		env.cleanup()
		return nil, err
	}

	srcModDir := filepath.Join(absRoot, "mod", "eucli-factorio-agent")
	dstModDir := filepath.Join(env.modsDir, "eucli-factorio-agent")
	if err := copyDirRecursive(srcModDir, dstModDir); err != nil {
		env.cleanup()
		return nil, fmt.Errorf("复制模组至隔离目录失败: %w", err)
	}
	if err := writeModList(filepath.Join(env.modsDir, "mod-list.json"), env.hasSpaceAge); err != nil {
		env.cleanup()
		return nil, err
	}
	return env, nil
}

func resolveReadDataDir(absBin string) (string, error) {
	candidates := []string{
		filepath.Clean(filepath.Join(filepath.Dir(absBin), "..", "..", "data")),
		filepath.Clean(filepath.Join(filepath.Dir(absBin), "data")),
	}
	for _, c := range candidates {
		if dirExists(c) {
			return c, nil
		}
	}
	return "", fmt.Errorf("未在 Factorio 安装目录找到 data 目录（基于 %s）", absBin)
}

func writeIsolatedConfigINI(path, readDataDir, writeDataDir string) error {
	content := fmt.Sprintf("[path]\nread-data=%s\nwrite-data=%s\n",
		filepath.ToSlash(readDataDir),
		filepath.ToSlash(writeDataDir),
	)
	return os.WriteFile(path, []byte(content), 0o644)
}

func writeModList(path string, enableSpaceAge bool) error {
	list := modListFile{
		Mods: []modListEntry{
			{Name: "base", Enabled: true},
			{Name: "elevated-rails", Enabled: enableSpaceAge},
			{Name: "quality", Enabled: enableSpaceAge},
			{Name: "recycler", Enabled: enableSpaceAge},
			{Name: "space-age", Enabled: enableSpaceAge},
			{Name: "eucli-factorio-agent", Enabled: true},
		},
	}
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return os.WriteFile(path, raw, 0o644)
}

func writeServerSettings(path string) error {
	cfg := serverSettingsFile{
		Name: "eucli-factorio-agent-e2e",
		Visibility: serverSettingsVisibility{
			Public: false,
			LAN:    false,
		},
		RequireUserVerification: false,
		AutoPause:               false,
		AutosaveInterval:        0,
		AllowCommands:           "admins-only",
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return os.WriteFile(path, raw, 0o644)
}

func findFreeTCPPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("分配回环 TCP 端口失败: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		return 0, err
	}
	return port, nil
}

func findFreeUDPPort() (int, error) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("分配回环 UDP 端口失败: %w", err)
	}
	port := pc.LocalAddr().(*net.UDPAddr).Port
	if err := pc.Close(); err != nil {
		return 0, err
	}
	return port, nil
}

func generateEphemeralPassword() (string, error) {
	buf := make([]byte, ephemeralPassBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成随机 RCON 密码失败: %w", err)
	}
	return "efa-" + hex.EncodeToString(buf), nil
}

func waitCtxTimer(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer func() {
		if !t.Stop() {
			select {
			case <-t.C:
			default:
			}
		}
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func buildProductBinaries(ctx context.Context, absRoot, outDir string) (string, string, error) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", "", err
	}
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	cliBin := filepath.Join(outDir, "efactorio"+ext)
	mcpBin := filepath.Join(outDir, "efactorio-mcp"+ext)

	if err := buildGoBinary(ctx, absRoot, "./cmd/efactorio", cliBin); err != nil {
		return "", "", fmt.Errorf("编译 efactorio 失败: %w", err)
	}
	if err := buildGoBinary(ctx, absRoot, "./cmd/efactorio-mcp", mcpBin); err != nil {
		return "", "", fmt.Errorf("编译 efactorio-mcp 失败: %w", err)
	}
	return cliBin, mcpBin, nil
}

func buildGoBinary(ctx context.Context, absRoot, pkg, outPath string) error {
	cmd := exec.CommandContext(ctx, "go", "build", "-trimpath", "-o", outPath, pkg)
	cmd.Dir = absRoot
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%w: %s", err, trimTail(out.String(), 2000))
	}
	return nil
}

func createIsolatedSave(ctx context.Context, env *isolatedEnv, savePath string) error {
	cmd := exec.CommandContext(ctx, env.binPath,
		"--config", env.configPath,
		"--mod-directory", env.modsDir,
		"--create", savePath,
	)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("Factorio --create 建档失败: %w\n%s", err, trimTail(out.String(), 3000))
	}
	if _, err := os.Stat(savePath); err != nil {
		return fmt.Errorf("Factorio --create 未产出存档 (%s): %w", savePath, err)
	}
	return nil
}

func dumpFactorioData(ctx context.Context, env *isolatedEnv, budget time.Duration) (string, error) {
	dumpCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	cmd := exec.CommandContext(dumpCtx, env.binPath,
		"--config", env.configPath,
		"--mod-directory", env.modsDir,
		"--dump-data",
	)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("Factorio --dump-data 失败: %w\n%s", err, trimTail(out.String(), 3000))
	}
	dumpPath := filepath.Join(env.writeDataDir, "script-output", "data-raw-dump.json")
	st, err := os.Stat(dumpPath)
	if err != nil {
		return "", fmt.Errorf("未找到 data-raw-dump.json (%s): %w", dumpPath, err)
	}
	if st.Size() <= minDumpSizeBytes {
		return "", fmt.Errorf("data-raw-dump.json 体积异常偏小: %d bytes (期望 > %d)", st.Size(), minDumpSizeBytes)
	}
	return dumpPath, nil
}
