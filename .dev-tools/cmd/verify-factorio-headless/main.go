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
	envFactorioBin     = "EUCLI_FACTORIO_BIN"
	envFactorioRequire = "EUCLI_FACTORIO_REQUIRE"
	defaultScenarioSec = 180
	defaultTestTicks   = 3600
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
	timeoutSec := fs.Int("timeout-sec", defaultScenarioSec, "单次无头测试超时秒数")
	require := fs.Bool("require", false, "未配置 Factorio 二进制时是否直接失败（默认读 EUCLI_FACTORIO_REQUIRE=1）")
	fs.Usage = func() {}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = fmt.Fprintln(stdout, "用法: verify-factorio-headless [--root <DIR>] [--tier 1|2|3] [--factorio-bin <PATH>] [--require]")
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
		_, _ = fmt.Fprintf(stdout, "[verify-factorio-headless] SKIP: 未显式指定 %s（默认由云端 CI 下载官方 2.1 无头服务端执行，绝不触碰宿主机本地游戏目录）\n", envFactorioBin)
		return 0
	}

	budget := time.Duration(*timeoutSec) * time.Second
	switch *tier {
	case 1:
		if err := runTier1Scenario(absRoot, binPath, *ticks, budget, stdout, stderr); err != nil {
			_, _ = fmt.Fprintf(stderr, "[verify-factorio-headless] FAIL (tier 1): %v\n", err)
			return 1
		}
		return 0
	case 2, 3:
		_, _ = fmt.Fprintf(stderr, "[verify-factorio-headless] tier %d 将在阶段三接入完整双角色真机 E2E 与长时稳态回放\n", *tier)
		return 2
	default:
		_, _ = fmt.Fprintf(stderr, "[verify-factorio-headless] 非法 tier=%d（支持 1 | 2 | 3）\n", *tier)
		return 2
	}
}
