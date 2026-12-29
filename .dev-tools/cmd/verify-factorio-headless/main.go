package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"eucli-factorio-agent-devtools/common/toolutil"
)

const (
	envFactorioBin        = "EUCLI_FACTORIO_BIN"
	envFactorioRequire    = "EUCLI_FACTORIO_REQUIRE"
	defaultScenarioSec    = 180
	defaultTestTicks      = 3600
	defaultBenchmarkTicks = 3600
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	fs := flag.NewFlagSet("verify-factorio-headless", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", ".", "目标仓库根目录")
	tier := fs.Int("tier", 1, "无头测试层级（1=2.1原生场景自检 | 2=无头服真机E2E | 3=基准稳态回放）")
	binFlag := fs.String("factorio-bin", "", "显式指定 Factorio 无头可执行文件路径（严禁自动探测宿主机游戏目录）")
	ticks := fs.Int("test-ticks", defaultTestTicks, "Tier 1 最大推演 tick 上限")
	benchTicks := fs.Int("benchmark-ticks", defaultBenchmarkTicks, "Tier 3 --benchmark 推演 tick 数")
	timeoutSec := fs.Int("timeout-sec", defaultScenarioSec, "单次无头测试超时秒数")
	require := fs.Bool("require", false, "未配置 Factorio 二进制时是否直接失败（默认读 EUCLI_FACTORIO_REQUIRE=1）")
	fs.Usage = func() {}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = fmt.Fprintln(stdout, "用法: verify-factorio-headless [--root <DIR>] [--tier 1|2|3] [--factorio-bin <PATH>] [--test-ticks <N>] [--benchmark-ticks <N>] [--timeout-sec <SEC>] [--require]")
			fs.SetOutput(stdout)
			fs.PrintDefaults()
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "[verify-factorio-headless] 不支持位置参数: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}
	if err := validateRunFlags(*tier, *ticks, *benchTicks, *timeoutSec); err != nil {
		_, _ = fmt.Fprintf(stderr, "[verify-factorio-headless] %v\n", err)
		return 2
	}

	absRoot, err := toolutil.ResolveExistingDir(*root)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "[verify-factorio-headless] %v\n", err)
		return 2
	}

	binPath := strings.TrimSpace(*binFlag)
	if binPath == "" {
		binPath = strings.TrimSpace(os.Getenv(envFactorioBin))
	}
	mustRun := *require || strings.TrimSpace(os.Getenv(envFactorioRequire)) == "1"
	if binPath == "" {
		if mustRun {
			_, _ = fmt.Fprintf(stderr, "[verify-factorio-headless] FAIL: 已要求强跑无头真机测试，但未通过 --factorio-bin 或 %s 指定隔离 Factorio 可执行文件\n", envFactorioBin)
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "[verify-factorio-headless] SKIP (tier %d): 未显式指定 %s（默认由云端 CI 下载官方 2.1 无头服务端执行，绝不触碰宿主机本地游戏目录）\n", *tier, envFactorioBin)
		return 0
	}

	budget := time.Duration(*timeoutSec) * time.Second
	var runErr error
	switch *tier {
	case 1:
		runErr = runTier1Scenario(absRoot, binPath, *ticks, budget, stdout, stderr)
	case 2:
		runErr = runTier2ServerE2E(absRoot, binPath, budget, stdout, stderr)
	case 3:
		runErr = runTier3Benchmark(absRoot, binPath, *benchTicks, budget, stdout, stderr)
	}
	if runErr != nil {
		_, _ = fmt.Fprintf(stderr, "[verify-factorio-headless] FAIL (tier %d): %v\n", *tier, runErr)
		return 1
	}
	return 0
}

func validateRunFlags(tier, testTicks, benchTicks, timeoutSec int) error {
	if tier < 1 || tier > 3 {
		return fmt.Errorf("非法 tier=%d（支持 1 | 2 | 3）", tier)
	}
	if testTicks <= 0 {
		return fmt.Errorf("非法 --test-ticks=%d（必须 > 0）", testTicks)
	}
	if benchTicks <= 0 {
		return fmt.Errorf("非法 --benchmark-ticks=%d（必须 > 0）", benchTicks)
	}
	if timeoutSec <= 0 {
		return fmt.Errorf("非法 --timeout-sec=%d（必须 > 0）", timeoutSec)
	}
	return nil
}
