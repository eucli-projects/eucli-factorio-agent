package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type selftestResult struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail"`
}

type selftestReport struct {
	Passed   bool             `json:"passed"`
	Tick     uint64           `json:"tick"`
	SpaceAge bool             `json:"space_age"`
	Results  []selftestResult `json:"results"`
}

type modListFile struct {
	Mods []modListEntry `json:"mods"`
}

type modListEntry struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}

func runTier1Scenario(absRoot, binPath string, testTicks int, budget time.Duration, stdout, stderr io.Writer) error {
	absBin, err := filepath.Abs(binPath)
	if err != nil {
		return fmt.Errorf("解析 Factorio 路径失败: %w", err)
	}
	if _, err := os.Stat(absBin); err != nil {
		return fmt.Errorf("Factorio 可执行文件不存在 (%s): %w", absBin, err)
	}

	readDataDir, err := resolveReadDataDir(absBin)
	if err != nil {
		return err
	}

	workDir, err := os.MkdirTemp("", "eucli-factorio-tier1-*")
	if err != nil {
		return fmt.Errorf("创建隔离工作目录失败: %w", err)
	}
	defer func() { _ = os.RemoveAll(workDir) }()

	writeDataDir := filepath.Join(workDir, "write-data")
	modsDir := filepath.Join(workDir, "mods")
	if err := os.MkdirAll(writeDataDir, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(modsDir, 0o755); err != nil {
		return err
	}

	cfgPath := filepath.Join(workDir, "config.ini")
	if err := writeIsolatedConfigINI(cfgPath, readDataDir, writeDataDir); err != nil {
		return err
	}

	srcModDir := filepath.Join(absRoot, "mod", "eucli-factorio-agent")
	dstModDir := filepath.Join(modsDir, "eucli-factorio-agent")
	if err := copyDirRecursive(srcModDir, dstModDir); err != nil {
		return fmt.Errorf("复制模组至隔离目录失败: %w", err)
	}

	hasSpaceAge := dirExists(filepath.Join(readDataDir, "space-age"))
	if err := writeModList(filepath.Join(modsDir, "mod-list.json"), hasSpaceAge); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()

	cmdArgs := []string{
		"--config", cfgPath,
		"--mod-directory", modsDir,
		"--check-unused-prototype-data",
		"--test-scenario", "eucli-factorio-agent/selftest",
		"--test-ticks", strconv.Itoa(testTicks),
	}
	cmd := exec.CommandContext(ctx, absBin, cmdArgs...)
	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf

	runErr := cmd.Run()
	reportPath := filepath.Join(writeDataDir, "script-output", "eucli-selftest-report.json")
	rep, repErr := readSelftestReport(reportPath)

	if runErr != nil {
		_, _ = fmt.Fprintf(stderr, "--- factorio tier1 output ---\n%s\n", trimTail(outBuf.String(), 4000))
		if repErr == nil {
			printSelftestCases(stderr, rep)
		}
		return fmt.Errorf("Factorio 2.1 --test-scenario 执行失败: %w", runErr)
	}
	if repErr != nil {
		_, _ = fmt.Fprintf(stderr, "--- factorio tier1 output ---\n%s\n", trimTail(outBuf.String(), 4000))
		return fmt.Errorf("读取自检报告失败 (%s): %w", reportPath, repErr)
	}
	printSelftestCases(stdout, rep)
	if !rep.Passed {
		return fmt.Errorf("自检报告标记 passed=false")
	}
	_, _ = fmt.Fprintf(stdout, "[verify-factorio-headless] PASS (tier 1): %d cases passed at tick=%d (space_age=%v)\n",
		len(rep.Results), rep.Tick, rep.SpaceAge)
	return nil
}

func resolveReadDataDir(absBin string) (string, error) {
	// Standard Factorio layout: <install>/bin/x64/factorio -> <install>/data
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

func readSelftestReport(path string) (selftestReport, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return selftestReport{}, err
	}
	var rep selftestReport
	if err := json.Unmarshal(raw, &rep); err != nil {
		return selftestReport{}, err
	}
	return rep, nil
}

func printSelftestCases(w io.Writer, rep selftestReport) {
	for _, r := range rep.Results {
		mark := "PASS"
		if !r.Passed {
			mark = "FAIL"
		}
		_, _ = fmt.Fprintf(w, "  [%s] %s (%s)\n", mark, r.Name, r.Detail)
	}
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

func trimTail(s string, maxChars int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxChars {
		return s
	}
	return "...(truncated)...\n" + s[len(s)-maxChars:]
}
