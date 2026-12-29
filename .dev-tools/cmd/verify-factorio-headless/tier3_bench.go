package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var benchmarkSummaryRe = regexp.MustCompile(`Performed\s+(\d+)\s+updates\s+in\s+([0-9]+(?:\.[0-9]+)?)\s+ms`)

type benchmarkMetrics struct {
	Ticks     int
	TotalMs   float64
	MsPerTick float64
	UPS       float64
}

func parseBenchmarkOutput(out string) (benchmarkMetrics, error) {
	m := benchmarkSummaryRe.FindStringSubmatch(out)
	if len(m) != 3 {
		return benchmarkMetrics{}, fmt.Errorf("未能从 --benchmark 输出解析汇总行（Performed <N> updates in <X> ms）")
	}
	ticks, err := strconv.Atoi(m[1])
	if err != nil || ticks <= 0 {
		return benchmarkMetrics{}, fmt.Errorf("非法 benchmark ticks %q", m[1])
	}
	totalMs, err := strconv.ParseFloat(m[2], 64)
	if err != nil || totalMs <= 0 {
		return benchmarkMetrics{}, fmt.Errorf("非法 benchmark totalMs %q", m[2])
	}
	msPerTick := totalMs / float64(ticks)
	return benchmarkMetrics{
		Ticks:     ticks,
		TotalMs:   totalMs,
		MsPerTick: msPerTick,
		UPS:       1000.0 / msPerTick,
	}, nil
}

func hasLuaBenchmarkError(out string) string {
	markers := []string{
		"Error while running event",
		"Script error",
		"Error MainLoop",
	}
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		for _, m := range markers {
			if strings.Contains(line, m) {
				return strings.TrimSpace(line)
			}
		}
	}
	return ""
}

func runTier3Benchmark(absRoot, binPath string, benchTicks int, budget time.Duration, stdout, stderr io.Writer) error {
	env, err := prepareIsolatedEnv(absRoot, binPath, "eucli-factorio-tier3-*")
	if err != nil {
		return err
	}
	defer env.cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()

	savePath := filepath.Join(env.workDir, "bench-save.zip")
	if err := createIsolatedSave(ctx, env, savePath); err != nil {
		return err
	}

	cmd := exec.CommandContext(ctx, env.binPath,
		"--config", env.configPath,
		"--mod-directory", env.modsDir,
		"--benchmark", savePath,
		"--benchmark-ticks", strconv.Itoa(benchTicks),
		"--benchmark-runs", "1",
	)
	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf

	runErr := cmd.Run()
	rawOut := outBuf.String()
	if runErr != nil {
		_, _ = fmt.Fprintf(stderr, "--- factorio tier3 output ---\n%s\n", trimTail(rawOut, 4000))
		return fmt.Errorf("Factorio --benchmark 执行失败: %w", runErr)
	}
	if luaErr := hasLuaBenchmarkError(rawOut); luaErr != "" {
		_, _ = fmt.Fprintf(stderr, "--- factorio tier3 output ---\n%s\n", trimTail(rawOut, 4000))
		return fmt.Errorf("检测到模组 Lua 运行期错误: %s", luaErr)
	}
	metrics, err := parseBenchmarkOutput(rawOut)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "--- factorio tier3 output ---\n%s\n", trimTail(rawOut, 4000))
		return err
	}
	_, _ = fmt.Fprintf(stdout, "  [PASS] benchmark_steady_state (ticks=%d total=%.2fms avg=%.4fms/tick effective_ups=%.1f)\n",
		metrics.Ticks, metrics.TotalMs, metrics.MsPerTick, metrics.UPS)
	_, _ = fmt.Fprintf(stdout, "[verify-factorio-headless] PASS (tier 3): %d ticks in %.2f ms (%.4f ms/tick, %.1f UPS, zero Lua errors)\n",
		metrics.Ticks, metrics.TotalMs, metrics.MsPerTick, metrics.UPS)
	return nil
}
