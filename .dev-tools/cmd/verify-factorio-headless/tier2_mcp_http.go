package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
)

func runCaller3HTTPMCP(
	ctx context.Context,
	cfg tier2MCPConfig,
	stdout io.Writer,
	readyCh chan<- struct{},
	goMove <-chan struct{},
) (int, error) {
	client, err := startHTTPMCP(ctx, cfg.mcpBin,
		"--transport", "http",
		"--listen", "127.0.0.1:0",
		"--data-dir", cfg.dataDir,
		"--server", "live",
		"--actor", "beta",
		"--lock-actor",
		"--data-file", cfg.dumpPath,
	)
	if err != nil {
		return 0, fmt.Errorf("start HTTP MCP: %w", err)
	}
	defer client.Close()

	passed := 0
	if err := httpHandshakeAndClaim(ctx, client, stdout, &passed); err != nil {
		return passed, err
	}

	betaSite, err := pickMCPMoveSite(func(pos point2D) ([]buildableCandidate, error) {
		return mcpFindBuildableHTTP(ctx, client, "wooden-chest", pos)
	}, cfg.betaStartPos, cfg.betaStartPos)
	if err != nil {
		return passed, fmt.Errorf("find beta site: %w", err)
	}

	close(readyCh)
	select {
	case <-goMove:
	case <-ctx.Done():
		return passed, ctx.Err()
	}

	if err := httpConcurrentMoveAndChecks(ctx, client, betaSite, stdout, &passed); err != nil {
		return passed, err
	}
	if err := client.DeleteSession(ctx); err != nil {
		return passed, err
	}
	recordPass(stdout, &passed, "mcp_http_session_delete", "DELETE /mcp -> 204")
	return passed, nil
}

func httpHandshakeAndClaim(ctx context.Context, client *httpMCPClient, stdout io.Writer, passed *int) error {
	if err := client.Healthz(ctx); err != nil {
		return err
	}
	initResp, err := client.Call(ctx, "initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"clientInfo":      map[string]any{"name": "tier2-e2e-http", "version": "1.0.0"},
		"capabilities":    map[string]any{},
	})
	if err != nil {
		return fmt.Errorf("HTTP initialize: %w", err)
	}
	if err := verifyInitResult(initResp.Result); err != nil {
		return err
	}
	if err := client.Notify(ctx, "notifications/initialized"); err != nil {
		return err
	}
	listResp, err := client.Call(ctx, "tools/list", map[string]any{})
	if err != nil {
		return fmt.Errorf("HTTP tools/list: %w", err)
	}
	if err := verifyToolsListCount(listResp.Result, expectedMCPToolCount); err != nil {
		return err
	}
	if _, _, err := mustHTTPToolOK(ctx, client, "actor_claim", map[string]any{"actor_id": "beta"}); err != nil {
		return err
	}
	recordPass(stdout, passed, "mcp_http_handshake_and_claim", fmt.Sprintf("healthz=200 tools=%d beta claimed", expectedMCPToolCount))
	return nil
}

func httpConcurrentMoveAndChecks(ctx context.Context, client *httpMCPClient, betaSite point2D, stdout io.Writer, passed *int) error {
	_, mvEnv, err := mustHTTPToolOK(ctx, client, "actor_move", map[string]any{
		"position": map[string]any{"x": betaSite.X, "y": betaSite.Y},
		"wait_ms":  15000,
	})
	if err != nil {
		return fmt.Errorf("concurrent beta move: %w", err)
	}
	var mvSub cliSubmitData
	if err := json.Unmarshal(mvEnv.Data, &mvSub); err != nil || !mvSub.Completed {
		return fmt.Errorf("concurrent beta move incomplete: %s", string(mvEnv.Data))
	}
	recordPass(stdout, passed, "mcp_http_concurrent_move", fmt.Sprintf("beta arrived near (%.1f,%.1f)", betaSite.X, betaSite.Y))

	_, annEnv, err := mustHTTPToolOK(ctx, client, "blueprint_plan", map[string]any{
		"op":       "annotate",
		"tag":      "e2e-mcp",
		"position": map[string]any{"x": betaSite.X, "y": betaSite.Y},
		"text":     "MCP_HTTP_OK",
	})
	if err != nil {
		return err
	}
	var annSub cliSubmitData
	var annAdd struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(annEnv.Data, &annSub); err != nil || json.Unmarshal(annSub.Data, &annAdd) != nil || annAdd.Count < 1 {
		return fmt.Errorf("mcp annotate add expected count>=1, got %s", string(annEnv.Data))
	}

	_, clrEnv, err := mustHTTPToolOK(ctx, client, "blueprint_plan", map[string]any{
		"op":    "annotate",
		"clear": true,
		"tag":   "e2e-mcp",
	})
	if err != nil {
		return err
	}
	var clrSub cliSubmitData
	var annClr struct {
		Cleared int `json:"cleared"`
	}
	if err := json.Unmarshal(clrEnv.Data, &clrSub); err != nil || json.Unmarshal(clrSub.Data, &annClr) != nil || annClr.Cleared < 1 {
		return fmt.Errorf("mcp annotate clear expected cleared>=1, got %s", string(clrEnv.Data))
	}
	recordPass(stdout, passed, "mcp_http_annotate", fmt.Sprintf("added=%d cleared=%d", annAdd.Count, annClr.Cleared))

	// Lease fence isolation: locked to beta, must reject alpha write.
	fenceRes, fenceEnv, err := client.CallTool(ctx, "actor_move", map[string]any{
		"actor_id": "alpha",
		"position": map[string]any{"x": 0, "y": 0},
	})
	if err != nil {
		return err
	}
	if err := assertMCPError(fenceRes, fenceEnv, "UNAUTHORIZED", "not_happened"); err != nil {
		return fmt.Errorf("http lease fence: %w", err)
	}
	recordPass(stdout, passed, "mcp_http_lease_fence", "cross-actor alpha rejected UNAUTHORIZED")

	// Zero-cheat red line: assembling-machine-3 not in beta inventory.
	placeRes, placeEnv, err := client.CallTool(ctx, "actor_place", map[string]any{
		"name":     "assembling-machine-3",
		"position": map[string]any{"x": betaSite.X, "y": betaSite.Y},
	})
	if err != nil {
		return err
	}
	if err := assertMCPError(placeRes, placeEnv, "NO_ITEMS", "not_happened"); err != nil {
		return fmt.Errorf("http zero-cheat NO_ITEMS: %w", err)
	}
	recordPass(stdout, passed, "mcp_http_zero_cheat_no_items", "code=NO_ITEMS effect=not_happened")

	snapRes, snapEnv, err := mustHTTPToolOK(ctx, client, "world_snapshot", map[string]any{
		"mode":   "auto",
		"width":  24,
		"height": 24,
	})
	if err != nil {
		return err
	}
	if err := verifyMCPVisualSnapshot(snapRes, snapEnv, "mcp_http_world_snapshot_image", stdout, passed); err != nil {
		return err
	}
	return nil
}

func mcpFindBuildableStdio(client *stdioMCPClient, entity string, center point2D) ([]buildableCandidate, error) {
	_, env, err := mustStdioToolOK(client, "blueprint_plan", map[string]any{
		"op":          "find_buildable",
		"entity_name": entity,
		"position":    map[string]any{"x": center.X, "y": center.Y},
		"radius":      24,
	})
	if err != nil {
		return nil, err
	}
	var out struct {
		Candidates luaSlice[buildableCandidate] `json:"candidates"`
	}
	if err := json.Unmarshal(env.Data, &out); err != nil {
		return nil, err
	}
	return out.Candidates, nil
}

func mcpFindBuildableHTTP(ctx context.Context, client *httpMCPClient, entity string, center point2D) ([]buildableCandidate, error) {
	_, env, err := mustHTTPToolOK(ctx, client, "blueprint_plan", map[string]any{
		"op":          "find_buildable",
		"entity_name": entity,
		"position":    map[string]any{"x": center.X, "y": center.Y},
		"radius":      24,
	})
	if err != nil {
		return nil, err
	}
	var out struct {
		Candidates luaSlice[buildableCandidate] `json:"candidates"`
	}
	if err := json.Unmarshal(env.Data, &out); err != nil {
		return nil, err
	}
	return out.Candidates, nil
}

func pickMCPMoveSite(finder func(point2D) ([]buildableCandidate, error), startPos, curPos point2D) (point2D, error) {
	offsets := []point2D{
		{X: 8, Y: 6},
		{X: -8, Y: 6},
		{X: 8, Y: -6},
		{X: -8, Y: -6},
		{X: 0, Y: 0},
	}
	var fallback point2D
	hasFallback := false
	for _, off := range offsets {
		cands, err := finder(point2D{X: curPos.X + off.X, Y: curPos.Y + off.Y})
		if err != nil || len(cands) == 0 {
			continue
		}
		for _, c := range cands {
			if !hasFallback {
				fallback = c.Center
				hasFallback = true
			}
			if dist2D(c.Center, startPos) >= 3.0 && dist2D(c.Center, curPos) >= 2.5 {
				return c.Center, nil
			}
		}
	}
	if hasFallback {
		return fallback, nil
	}
	return point2D{}, fmt.Errorf("no buildable candidate found near (%.1f,%.1f)", curPos.X, curPos.Y)
}

func pickFarCancelTarget(finder func(point2D) ([]buildableCandidate, error), startPos, curPos point2D) point2D {
	offsets := []point2D{
		{X: 24, Y: 0},
		{X: 0, Y: 24},
		{X: -24, Y: 0},
		{X: 0, Y: -24},
	}
	for _, off := range offsets {
		probe := point2D{X: curPos.X + off.X, Y: curPos.Y + off.Y}
		cands, err := finder(probe)
		if err != nil {
			continue
		}
		for _, c := range cands {
			if dist2D(c.Center, curPos) >= 16.0 && dist2D(c.Center, startPos) >= 4.0 {
				return c.Center
			}
		}
	}
	return point2D{X: curPos.X + 24, Y: curPos.Y}
}

func mustStdioToolOK(client *stdioMCPClient, name string, args map[string]any) (mcpToolCallResult, mcpToolEnvelope, error) {
	res, env, err := client.CallTool(name, args)
	if err != nil {
		return res, env, fmt.Errorf("stdio tool %s: %w", name, err)
	}
	if res.IsError || !env.OK {
		return res, env, fmt.Errorf("stdio tool %s failed: isError=%v err=%+v", name, res.IsError, env.Error)
	}
	return res, env, nil
}

func mustHTTPToolOK(ctx context.Context, client *httpMCPClient, name string, args map[string]any) (mcpToolCallResult, mcpToolEnvelope, error) {
	res, env, err := client.CallTool(ctx, name, args)
	if err != nil {
		return res, env, fmt.Errorf("http tool %s: %w", name, err)
	}
	if res.IsError || !env.OK {
		return res, env, fmt.Errorf("http tool %s failed: isError=%v err=%+v", name, res.IsError, env.Error)
	}
	return res, env, nil
}

func assertMCPError(res mcpToolCallResult, env mcpToolEnvelope, wantCode, wantEffect string) error {
	if !res.IsError || env.OK || env.Error == nil {
		return fmt.Errorf("expected isError=true ok=false, got isError=%v ok=%v err=%+v", res.IsError, env.OK, env.Error)
	}
	if env.Error.Code != wantCode {
		return fmt.Errorf("expected code=%q, got %q (%s)", wantCode, env.Error.Code, env.Error.Message)
	}
	if wantEffect != "" && env.Error.Effect != wantEffect {
		return fmt.Errorf("expected effect=%q, got %q", wantEffect, env.Error.Effect)
	}
	return nil
}

func verifyInitResult(raw json.RawMessage) error {
	var init struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name string `json:"name"`
		} `json:"serverInfo"`
	}
	if err := json.Unmarshal(raw, &init); err != nil {
		return fmt.Errorf("decode initialize result: %w", err)
	}
	if init.ProtocolVersion == "" || init.ServerInfo.Name != "efactorio-mcp" {
		return fmt.Errorf("unexpected initialize result: version=%q name=%q", init.ProtocolVersion, init.ServerInfo.Name)
	}
	return nil
}

func verifyToolsListCount(raw json.RawMessage, want int) error {
	var list struct {
		Tools []json.RawMessage `json:"tools"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return fmt.Errorf("decode tools/list result: %w", err)
	}
	if len(list.Tools) != want {
		return fmt.Errorf("expected %d MCP tools, got %d", want, len(list.Tools))
	}
	return nil
}
