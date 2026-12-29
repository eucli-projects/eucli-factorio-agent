package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"
)

const expectedMCPToolCount = 20

type tier2MCPConfig struct {
	mcpBin        string
	dataDir       string
	dumpPath      string
	alphaStartPos point2D
	alphaCurPos   point2D
	betaStartPos  point2D
	stdout        io.Writer
	stderr        io.Writer
}

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

func runTier2MCPSuite(ctx context.Context, cfg tier2MCPConfig) (int, error) {
	suiteCtx, cancelSuite := context.WithCancel(ctx)
	defer cancelSuite()

	outW := &syncWriter{w: cfg.stdout}
	alphaReady := make(chan struct{})
	betaReady := make(chan struct{})
	goMove := make(chan struct{})

	go func() {
		select {
		case <-alphaReady:
		case <-suiteCtx.Done():
			return
		}
		select {
		case <-betaReady:
		case <-suiteCtx.Done():
			return
		}
		close(goMove)
	}()

	var (
		wg         sync.WaitGroup
		stdioCount int
		httpCount  int
		stdioErr   error
		httpErr    error
	)

	wg.Add(2)
	go func() {
		defer wg.Done()
		stdioCount, stdioErr = runCaller2StdioMCP(suiteCtx, cfg, outW, alphaReady, goMove)
		if stdioErr != nil {
			cancelSuite()
		}
	}()
	go func() {
		defer wg.Done()
		httpCount, httpErr = runCaller3HTTPMCP(suiteCtx, cfg, outW, betaReady, goMove)
		if httpErr != nil {
			cancelSuite()
		}
	}()
	wg.Wait()

	if stdioErr != nil {
		return stdioCount + httpCount, fmt.Errorf("caller2(stdio): %w", stdioErr)
	}
	if httpErr != nil {
		return stdioCount + httpCount, fmt.Errorf("caller3(http): %w", httpErr)
	}
	return stdioCount + httpCount, nil
}

func runCaller2StdioMCP(
	ctx context.Context,
	cfg tier2MCPConfig,
	stdout io.Writer,
	readyCh chan<- struct{},
	goMove <-chan struct{},
) (int, error) {
	client, err := startStdioMCP(ctx, cfg.mcpBin,
		"--transport", "stdio",
		"--data-dir", cfg.dataDir,
		"--server", "live",
		"--actor", "alpha",
		"--lock-actor",
		"--data-file", cfg.dumpPath,
	)
	if err != nil {
		return 0, fmt.Errorf("start stdio MCP: %w", err)
	}
	closedClean := false
	defer func() {
		if !closedClean {
			client.ForceClose()
		}
	}()

	passed := 0
	if err := stdioHandshakeAndSetup(client, stdout, &passed); err != nil {
		return passed, err
	}

	alphaSite2, err := pickMCPMoveSite(func(pos point2D) ([]buildableCandidate, error) {
		return mcpFindBuildableStdio(client, "wooden-chest", pos)
	}, cfg.alphaStartPos, cfg.alphaCurPos)
	if err != nil {
		return passed, fmt.Errorf("find alpha second site: %w", err)
	}

	close(readyCh)
	select {
	case <-goMove:
	case <-ctx.Done():
		return passed, ctx.Err()
	}

	if err := stdioConcurrentMoveAndChecks(client, cfg.alphaStartPos, alphaSite2, stdout, &passed); err != nil {
		return passed, err
	}
	if err := stdioOfflineComputeChecks(client, stdout, &passed); err != nil {
		return passed, err
	}

	if err := client.CloseClean(); err != nil {
		return passed, err
	}
	closedClean = true
	recordPass(stdout, &passed, "mcp_stdio_clean_exit", "stdin EOF -> exit 0")
	return passed, nil
}

func stdioHandshakeAndSetup(client *stdioMCPClient, stdout io.Writer, passed *int) error {
	initResp, err := client.Call("initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"clientInfo":      map[string]any{"name": "tier2-e2e-stdio", "version": "1.0.0"},
		"capabilities":    map[string]any{},
	})
	if err != nil {
		return fmt.Errorf("initialize: %w", err)
	}
	if err := verifyInitResult(initResp.Result); err != nil {
		return err
	}
	if err := client.Notify("notifications/initialized", nil); err != nil {
		return fmt.Errorf("notifications/initialized: %w", err)
	}
	listResp, err := client.Call("tools/list", map[string]any{})
	if err != nil {
		return fmt.Errorf("tools/list: %w", err)
	}
	if err := verifyToolsListCount(listResp.Result, expectedMCPToolCount); err != nil {
		return err
	}
	recordPass(stdout, passed, "mcp_stdio_handshake_and_tools", fmt.Sprintf("tools=%d", expectedMCPToolCount))

	if _, _, err := mustStdioToolOK(client, "actor_claim", map[string]any{"actor_id": "alpha"}); err != nil {
		return err
	}
	if _, _, err := mustStdioToolOK(client, "world_overview", map[string]any{}); err != nil {
		return err
	}
	if _, _, err := mustStdioToolOK(client, "world_observe", map[string]any{
		"position":  map[string]any{"x": 0, "y": 0},
		"radius":    16,
		"max_bytes": 2048,
	}); err != nil {
		return err
	}
	if _, _, err := mustStdioToolOK(client, "actor_status", map[string]any{}); err != nil {
		return err
	}
	recordPass(stdout, passed, "mcp_stdio_claim_and_perception", "alpha claimed + overview/observe/status ok")

	snapRes, snapEnv, err := mustStdioToolOK(client, "world_snapshot", map[string]any{
		"mode":   "auto",
		"width":  24,
		"height": 24,
	})
	if err != nil {
		return err
	}
	if err := verifyMCPVisualSnapshot(snapRes, snapEnv, "mcp_world_snapshot_image", stdout, passed); err != nil {
		return err
	}
	return nil
}

func stdioConcurrentMoveAndChecks(client *stdioMCPClient, startPos, target point2D, stdout io.Writer, passed *int) error {
	_, env, err := mustStdioToolOK(client, "actor_move", map[string]any{
		"position": map[string]any{"x": target.X, "y": target.Y},
		"wait_ms":  15000,
	})
	if err != nil {
		return fmt.Errorf("concurrent alpha move: %w", err)
	}
	var sub cliSubmitData
	if err := json.Unmarshal(env.Data, &sub); err != nil || !sub.Completed {
		return fmt.Errorf("concurrent alpha move incomplete: %s", string(env.Data))
	}
	recordPass(stdout, passed, "mcp_stdio_concurrent_move", fmt.Sprintf("alpha arrived near (%.1f,%.1f)", target.X, target.Y))

	// Lease fence isolation: locked to alpha, must reject beta write.
	res, errEnv, err := client.CallTool("actor_move", map[string]any{
		"actor_id": "beta",
		"position": map[string]any{"x": 2, "y": 2},
	})
	if err != nil {
		return fmt.Errorf("lease fence call: %w", err)
	}
	if err := assertMCPError(res, errEnv, "UNAUTHORIZED", "not_happened"); err != nil {
		return fmt.Errorf("stdio lease fence: %w", err)
	}
	recordPass(stdout, passed, "mcp_stdio_lease_fence", "cross-actor beta rejected UNAUTHORIZED")

	// Bidirectional chat & overhead speech bubble via MCP stdio + lease fence rejection.
	_, sayEnv, err := mustStdioToolOK(client, "actor_say", map[string]any{
		"message": "MCP stdio chat ok",
	})
	if err != nil {
		return fmt.Errorf("mcp actor_say: %w", err)
	}
	var saySub cliSubmitData
	var sayData struct {
		ActorID     string  `json:"actor_id"`
		BubbleShown bool    `json:"bubble_shown"`
		BubbleID    *uint64 `json:"bubble_id"`
	}
	if err := json.Unmarshal(sayEnv.Data, &saySub); err != nil || !saySub.Completed || json.Unmarshal(saySub.Data, &sayData) != nil || !sayData.BubbleShown || sayData.BubbleID == nil {
		return fmt.Errorf("mcp actor_say unexpected result: %s", string(sayEnv.Data))
	}
	recordPass(stdout, passed, "mcp_stdio_actor_say", fmt.Sprintf("actor=%s bubble_shown=true bubble_id=%d", sayData.ActorID, *sayData.BubbleID))

	sayFenceRes, sayFenceEnv, err := client.CallTool("actor_say", map[string]any{
		"actor_id": "beta",
		"message":  "spoofed cross-actor chat",
	})
	if err != nil {
		return fmt.Errorf("actor_say lease fence call: %w", err)
	}
	if err := assertMCPError(sayFenceRes, sayFenceEnv, "UNAUTHORIZED", "not_happened"); err != nil {
		return fmt.Errorf("stdio actor_say lease fence: %w", err)
	}
	recordPass(stdout, passed, "mcp_stdio_actor_say_lease_fence", "cross-actor beta actor_say rejected UNAUTHORIZED")

	// Non-blocking priority cancellation: start long walk with wait_ms=50, immediately cancel.
	farTarget := pickFarCancelTarget(func(pos point2D) ([]buildableCandidate, error) {
		return mcpFindBuildableStdio(client, "wooden-chest", pos)
	}, startPos, target)
	_, startEnv, err := mustStdioToolOK(client, "actor_move", map[string]any{
		"position": map[string]any{"x": farTarget.X, "y": farTarget.Y},
		"wait_ms":  50,
	})
	if err != nil {
		return fmt.Errorf("start far move for cancel: %w", err)
	}
	var farSub cliSubmitData
	if err := json.Unmarshal(startEnv.Data, &farSub); err != nil {
		return fmt.Errorf("decode far move submit: %w", err)
	}
	if farSub.Completed || farSub.Receipt == nil || farSub.Receipt.Status != "running" {
		return fmt.Errorf("expected far move to remain running after 50ms, got %s", string(startEnv.Data))
	}
	_, cancelEnv, err := mustStdioToolOK(client, "task_cancel", map[string]any{
		"actor_id": "alpha",
		"reason":   "e2e-priority-cancel",
	})
	if err != nil {
		return fmt.Errorf("task_cancel: %w", err)
	}
	var cancelOut struct {
		Cancelled bool `json:"cancelled"`
	}
	if err := json.Unmarshal(cancelEnv.Data, &cancelOut); err != nil || !cancelOut.Cancelled {
		return fmt.Errorf("task_cancel expected cancelled=true, got %s", string(cancelEnv.Data))
	}
	recordPass(stdout, passed, "mcp_stdio_priority_cancel", fmt.Sprintf("task=%s cancelled=true", farSub.TaskID))
	return nil
}

func stdioOfflineComputeChecks(client *stdioMCPClient, stdout io.Writer, passed *int) error {
	_, ratioEnv, err := mustStdioToolOK(client, "calc_production", map[string]any{
		"mode":           "ratio",
		"recipe":         "electronic-circuit",
		"target_per_sec": 2,
	})
	if err != nil {
		return err
	}
	var ratio struct {
		MachinesNeeded float64 `json:"machines_needed"`
	}
	if err := json.Unmarshal(ratioEnv.Data, &ratio); err != nil || ratio.MachinesNeeded <= 0 {
		return fmt.Errorf("mcp calc_production ratio invalid: %s", string(ratioEnv.Data))
	}

	_, chainEnv, err := mustStdioToolOK(client, "calc_production", map[string]any{
		"mode":           "chain",
		"target_item":    "tungsten-plate",
		"target_per_sec": 1,
		"planet":         "vulcanus",
	})
	if err != nil {
		return err
	}
	var chain struct {
		Nodes []struct {
			Item    string `json:"item"`
			Machine string `json:"machine"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(chainEnv.Data, &chain); err != nil || len(chain.Nodes) == 0 {
		return fmt.Errorf("mcp calc_production chain invalid: %s", string(chainEnv.Data))
	}

	_, protoEnv, err := mustStdioToolOK(client, "proto_query", map[string]any{
		"mode": "recipe",
		"name": "electronic-circuit",
	})
	if err != nil {
		return err
	}
	var recSummary struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(protoEnv.Data, &recSummary); err != nil || recSummary.Name != "electronic-circuit" {
		return fmt.Errorf("mcp proto_query invalid: %s", string(protoEnv.Data))
	}

	_, encEnv, err := mustStdioToolOK(client, "blueprint_plan", map[string]any{
		"op":  "encode",
		"raw": sampleBlueprintRaw(),
	})
	if err != nil {
		return err
	}
	var encOut struct {
		Blueprint string `json:"blueprint"`
	}
	if err := json.Unmarshal(encEnv.Data, &encOut); err != nil || encOut.Blueprint == "" {
		return fmt.Errorf("mcp blueprint encode invalid: %s", string(encEnv.Data))
	}
	_, decEnv, err := mustStdioToolOK(client, "blueprint_plan", map[string]any{
		"op":        "decode",
		"blueprint": encOut.Blueprint,
	})
	if err != nil {
		return err
	}
	var decOut struct {
		EntityCount int `json:"entity_count"`
	}
	if err := json.Unmarshal(decEnv.Data, &decOut); err != nil || decOut.EntityCount != 1 {
		return fmt.Errorf("mcp blueprint decode expected entity_count=1, got %s", string(decEnv.Data))
	}
	recordPass(stdout, passed, "mcp_stdio_offline_compute",
		fmt.Sprintf("ratio=%.2f vulcanus_nodes=%d recipe=electronic-circuit bp_roundtrip=1", ratio.MachinesNeeded, len(chain.Nodes)))
	return nil
}
