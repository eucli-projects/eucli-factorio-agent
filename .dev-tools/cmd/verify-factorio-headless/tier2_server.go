package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

const (
	tier2BuildBudget      = 90 * time.Second
	tier2DumpBudget       = 90 * time.Second
	tier2ReadyBudget      = 60 * time.Second
	tier2ReadyPollDelay   = 250 * time.Millisecond
	tier2ServerLogTailMax = 4000
)

func runTier2ServerE2E(absRoot, binPath string, budget time.Duration, stdout, stderr io.Writer) error {
	env, err := prepareIsolatedEnv(absRoot, binPath, "eucli-factorio-tier2-*")
	if err != nil {
		return err
	}
	defer env.cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()

	buildCtx, cancelBuild := context.WithTimeout(ctx, tier2BuildBudget)
	defer cancelBuild()
	cliBin, mcpBin, err := buildProductBinaries(buildCtx, absRoot, filepath.Join(env.workDir, "bin"))
	if err != nil {
		return err
	}

	dumpPath, err := dumpFactorioData(ctx, env, tier2DumpBudget)
	if err != nil {
		return err
	}

	savePath := filepath.Join(env.workDir, "tier2-save.zip")
	if err := createIsolatedSave(ctx, env, savePath); err != nil {
		return err
	}

	settingsPath := filepath.Join(env.workDir, "server-settings.json")
	if err := writeServerSettings(settingsPath, env.readDataDir); err != nil {
		return err
	}

	udpPort, err := findFreeUDPPort()
	if err != nil {
		return err
	}
	rconPort, err := findFreeTCPPort()
	if err != nil {
		return err
	}
	rconPass, err := generateEphemeralPassword()
	if err != nil {
		return err
	}

	srvProc, srvLogs, err := startHeadlessServer(ctx, env, settingsPath, savePath, udpPort, rconPort, rconPass)
	if err != nil {
		return err
	}
	defer func() { _ = srvProc.Stop() }()

	var activeProbe *rconProbeClient
	dumpLogsOnErr := func(runErr error) error {
		if runErr != nil {
			if activeProbe != nil {
				dumpEngineDiagnostic(ctx, activeProbe, stderr)
			}
			_, _ = fmt.Fprintf(stderr, "--- factorio tier2 server logs (tail) ---\n%s\n", trimTail(srvLogs.String(), tier2ServerLogTailMax))
		}
		return runErr
	}

	readyCtx, cancelReady := context.WithTimeout(ctx, tier2ReadyBudget)
	defer cancelReady()
	probe, startTick, err := waitForRCONReady(readyCtx, "127.0.0.1", rconPort, rconPass, tier2ReadyPollDelay, srvProc)
	if err != nil {
		return dumpLogsOnErr(err)
	}
	activeProbe = probe
	defer func() { _ = probe.Close() }()

	cliDataDir := filepath.Join(env.workDir, "cli-data")
	cliOut, err := runTier2CLISuite(ctx, tier2CLIConfig{
		cliBin:   cliBin,
		dataDir:  cliDataDir,
		rconPort: rconPort,
		rconPass: rconPass,
		dumpPath: dumpPath,
		stdout:   stdout,
	})
	if err != nil {
		return dumpLogsOnErr(fmt.Errorf("CLI E2E suite failed: %w", err))
	}

	mcpPassed, err := runTier2MCPSuite(ctx, tier2MCPConfig{
		mcpBin:        mcpBin,
		dataDir:       cliDataDir,
		dumpPath:      dumpPath,
		alphaStartPos: cliOut.alphaStartPos,
		alphaCurPos:   cliOut.alphaCurPos,
		betaStartPos:  cliOut.betaStartPos,
		stdout:        stdout,
		stderr:        stderr,
	})
	if err != nil {
		return dumpLogsOnErr(fmt.Errorf("MCP concurrent E2E suite failed: %w", err))
	}

	truthPassed, err := verifyEngineTruth(ctx, probe, map[string]point2D{
		"alpha": cliOut.alphaStartPos,
		"beta":  cliOut.betaStartPos,
	}, startTick, stdout)
	if err != nil {
		return dumpLogsOnErr(fmt.Errorf("independent RCON engine truth probe failed: %w", err))
	}

	totalPassed := cliOut.passed + mcpPassed + truthPassed
	_, _ = fmt.Fprintf(stdout, "[verify-factorio-headless] PASS (tier 2): %d cases passed (CLI=%d + MCP=%d + RCON truth=%d)\n",
		totalPassed, cliOut.passed, mcpPassed, truthPassed)
	return nil
}

func startHeadlessServer(
	ctx context.Context,
	env *isolatedEnv,
	settingsPath, savePath string,
	udpPort, rconPort int,
	rconPass string,
) (*managedProcess, *syncBuffer, error) {
	args := []string{
		"--config", env.configPath,
		"--mod-directory", env.modsDir,
		"--server-settings", settingsPath,
		"--start-server", savePath,
		"--bind", net.JoinHostPort("127.0.0.1", strconv.Itoa(udpPort)),
		"--rcon-bind", net.JoinHostPort("127.0.0.1", strconv.Itoa(rconPort)),
		"--rcon-password", rconPass,
	}
	cmd := exec.CommandContext(ctx, env.binPath, args...)
	logs := &syncBuffer{}
	cmd.Stdout = logs
	cmd.Stderr = logs
	proc, err := startManagedProcess(cmd)
	if err != nil {
		return nil, logs, fmt.Errorf("启动 Factorio 无头服失败: %w", err)
	}
	return proc, logs, nil
}
