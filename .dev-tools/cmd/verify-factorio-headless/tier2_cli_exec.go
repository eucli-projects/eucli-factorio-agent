package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
)

type cliExecResult struct {
	exitCode int
	stdout   string
	stderr   string
}

type cliEnvelope struct {
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data"`
	Error *struct {
		Code    string         `json:"code"`
		Message string         `json:"message"`
		Details map[string]any `json:"details"`
	} `json:"error,omitempty"`
}

type cliRPCData struct {
	Server string          `json:"server"`
	RID    string          `json:"rid"`
	Tick   uint64          `json:"tick"`
	Data   json.RawMessage `json:"data"`
}

type cliSubmitData struct {
	RequestID string          `json:"request_id"`
	TaskID    string          `json:"task_id"`
	Completed bool            `json:"completed"`
	Tick      uint64          `json:"tick"`
	Data      json.RawMessage `json:"data"`
	Receipt   *struct {
		TaskID string `json:"task_id"`
		Status string `json:"status"`
	} `json:"receipt,omitempty"`
}

type buildableCandidate struct {
	Center   point2D `json:"center"`
	Distance float64 `json:"distance"`
}

type worldOverviewData struct {
	AsOfTick      uint64 `json:"as_of_tick"`
	Surface       string `json:"surface"`
	ChartedChunks int    `json:"charted_chunks"`
	PlanetProfile struct {
		MineableResources luaSlice[json.RawMessage] `json:"mineable_resources"`
	} `json:"planet_profile"`
}

// waitForChartedOverview polls world_overview until Factorio's asynchronous force.chart
// finishes charting the central chunks around the freshly claimed actors.
func waitForChartedOverview(ctx context.Context, cfg tier2CLIConfig) (worldOverviewData, error) {
	waitCtx, cancel := context.WithTimeout(ctx, cliChartReadyBudget)
	defer cancel()

	var last worldOverviewData
	for {
		var ov worldOverviewData
		if err := execCLIRPC(waitCtx, cfg, &ov, "world", "overview", "--actor", "alpha", "--json"); err != nil {
			return ov, err
		}
		last = ov
		if ov.AsOfTick > 0 && ov.Surface == "nauvis" && len(ov.PlanetProfile.MineableResources) > 0 && ov.ChartedChunks >= cliMinChartedChunks {
			return ov, nil
		}
		if err := waitCtxTimer(waitCtx, cliChartPollStep); err != nil {
			return last, fmt.Errorf("world overview not ready before timeout (tick=%d surface=%q charted=%d resources=%d): %w",
				last.AsOfTick, last.Surface, last.ChartedChunks, len(last.PlanetProfile.MineableResources), err)
		}
	}
}

func pickMoveAndGhostSites(cands []buildableCandidate, startPos point2D) (point2D, point2D) {
	moveSite := cands[0].Center
	bestDist := -1.0
	for _, c := range cands {
		d := dist2D(c.Center, startPos)
		if d >= cliMoveMinDistance && d <= 18.0 {
			moveSite = c.Center
			break
		}
		if d > bestDist {
			bestDist = d
			moveSite = c.Center
		}
	}
	ghostSite := moveSite
	for _, c := range cands {
		d := dist2D(c.Center, moveSite)
		if d >= 2.5 && d <= 8.0 {
			ghostSite = c.Center
			break
		}
	}
	return moveSite, ghostSite
}

func execCLIRaw(ctx context.Context, cfg tier2CLIConfig, args ...string) cliExecResult {
	cmdCtx, cancel := context.WithTimeout(ctx, cliCmdBudget)
	defer cancel()

	fullArgs := append([]string{"--data-dir", cfg.dataDir}, args...)
	cmd := exec.CommandContext(cmdCtx, cfg.cliBin, fullArgs...)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			code = -1
		}
	}
	return cliExecResult{exitCode: code, stdout: outBuf.String(), stderr: errBuf.String()}
}

func execCLIOK(ctx context.Context, cfg tier2CLIConfig, args ...string) (cliEnvelope, error) {
	res := execCLIRaw(ctx, cfg, args...)
	if res.exitCode != 0 {
		return cliEnvelope{}, fmt.Errorf("exit=%d stdout=%s stderr=%s", res.exitCode, trimTail(res.stdout, 500), trimTail(res.stderr, 500))
	}
	var env cliEnvelope
	if err := json.Unmarshal([]byte(res.stdout), &env); err != nil {
		return cliEnvelope{}, fmt.Errorf("decode JSON (%s): %w", trimTail(res.stdout, 400), err)
	}
	if !env.OK {
		return env, fmt.Errorf("ok=false: %s", trimTail(res.stdout, 400))
	}
	return env, nil
}

func execCLIRPC(ctx context.Context, cfg tier2CLIConfig, dst any, args ...string) error {
	env, err := execCLIOK(ctx, cfg, args...)
	if err != nil {
		return err
	}
	var rpc cliRPCData
	if err := json.Unmarshal(env.Data, &rpc); err != nil {
		return fmt.Errorf("decode rpc envelope: %w", err)
	}
	if err := json.Unmarshal(rpc.Data, dst); err != nil {
		return fmt.Errorf("decode rpc payload (%s): %w", trimTail(string(rpc.Data), 400), err)
	}
	return nil
}

func execCLISubmit(ctx context.Context, cfg tier2CLIConfig, args ...string) (cliSubmitData, error) {
	env, err := execCLIOK(ctx, cfg, args...)
	if err != nil {
		return cliSubmitData{}, err
	}
	var sub cliSubmitData
	if err := json.Unmarshal(env.Data, &sub); err != nil {
		return cliSubmitData{}, fmt.Errorf("decode submit payload: %w", err)
	}
	return sub, nil
}

func assertCLIError(res cliExecResult, wantExit int, wantCode, wantEffect string) error {
	if res.exitCode == 0 {
		return fmt.Errorf("expected non-zero exit code, got 0 stdout=%s", trimTail(res.stdout, 400))
	}
	if wantExit > 0 && res.exitCode != wantExit {
		return fmt.Errorf("expected exit=%d, got %d stdout=%s", wantExit, res.exitCode, trimTail(res.stdout, 400))
	}
	var env cliEnvelope
	if err := json.Unmarshal([]byte(res.stdout), &env); err != nil {
		return fmt.Errorf("decode error JSON (%s): %w", trimTail(res.stdout, 400), err)
	}
	if env.OK || env.Error == nil {
		return fmt.Errorf("expected ok=false with error object: %s", trimTail(res.stdout, 400))
	}
	if env.Error.Code != wantCode {
		return fmt.Errorf("expected code=%q, got %q (msg=%s)", wantCode, env.Error.Code, env.Error.Message)
	}
	if wantEffect != "" {
		eff, _ := env.Error.Details["effect"].(string)
		if eff != wantEffect {
			return fmt.Errorf("expected effect=%q, got %q", wantEffect, eff)
		}
	}
	return nil
}

func formatCoord(v float64) string {
	return strconv.FormatFloat(v, 'f', 2, 64)
}

func mustMarshalJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func recordPass(w io.Writer, count *int, name, detail string) {
	if count != nil {
		*count++
	}
	if w != nil {
		_, _ = fmt.Fprintf(w, "  [PASS] %s (%s)\n", name, detail)
	}
}
