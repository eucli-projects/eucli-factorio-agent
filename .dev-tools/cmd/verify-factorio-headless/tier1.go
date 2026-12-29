package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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

func runTier1Scenario(absRoot, binPath string, testTicks int, budget time.Duration, stdout, stderr io.Writer) error {
	env, err := prepareIsolatedEnv(absRoot, binPath, "eucli-factorio-tier1-*")
	if err != nil {
		return err
	}
	defer env.cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()

	cmdArgs := []string{
		"--config", env.configPath,
		"--mod-directory", env.modsDir,
		"--check-unused-prototype-data",
		"--test-scenario", "eucli-factorio-agent/selftest",
		"--test-ticks", strconv.Itoa(testTicks),
	}
	cmd := exec.CommandContext(ctx, env.binPath, cmdArgs...)
	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf

	runErr := cmd.Run()
	reportPath := filepath.Join(env.writeDataDir, "script-output", "eucli-selftest-report.json")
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
