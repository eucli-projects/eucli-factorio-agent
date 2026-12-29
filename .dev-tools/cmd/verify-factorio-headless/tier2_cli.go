package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

const (
	cliCmdBudget       = 45 * time.Second
	cliConflictExit    = 6
	cliMoveMinDistance = 4.0
)

type tier2CLIConfig struct {
	cliBin   string
	dataDir  string
	rconPort int
	rconPass string
	dumpPath string
	stdout   io.Writer
}

type tier2CLIOutcome struct {
	passed        int
	alphaEpoch    int64
	betaEpoch     int64
	alphaStartPos point2D
	betaStartPos  point2D
	alphaCurPos   point2D
}

func runTier2CLISuite(ctx context.Context, cfg tier2CLIConfig) (tier2CLIOutcome, error) {
	var out tier2CLIOutcome

	if err := cliCheckConfigAndPing(ctx, cfg, &out); err != nil {
		return out, err
	}
	if err := cliCheckActorsAndPerception(ctx, cfg, &out); err != nil {
		return out, err
	}
	ghostSite, err := cliCheckMovePlanAndAnnotate(ctx, cfg, &out)
	if err != nil {
		return out, err
	}
	if err := cliCheckSafetyRedLines(ctx, cfg, &out, ghostSite); err != nil {
		return out, err
	}
	if err := cliCheckOfflineCompute(ctx, cfg, &out); err != nil {
		return out, err
	}
	return out, nil
}

func cliCheckConfigAndPing(ctx context.Context, cfg tier2CLIConfig, out *tier2CLIOutcome) error {
	if _, err := execCLIOK(ctx, cfg, "config", "server", "add", "live",
		"--host", "127.0.0.1", "--port", strconv.Itoa(cfg.rconPort),
		"--password", cfg.rconPass, "--json"); err != nil {
		return fmt.Errorf("config server add: %w", err)
	}
	showRes := execCLIRaw(ctx, cfg, "config", "show", "--json")
	if showRes.exitCode != 0 {
		return fmt.Errorf("config show exit=%d stderr=%s", showRes.exitCode, showRes.stderr)
	}
	if strings.Contains(showRes.stdout, cfg.rconPass) || strings.Contains(showRes.stderr, cfg.rconPass) {
		return fmt.Errorf("config show leaked plaintext RCON password")
	}
	if !strings.Contains(showRes.stdout, "***") {
		return fmt.Errorf("config show missing redacted '***' placeholder")
	}
	recordPass(cfg.stdout, &out.passed, "cli_config_add_and_redact", "plaintext absent, redacted=***")

	var ping struct {
		Pong     bool `json:"pong"`
		SpaceAge bool `json:"space_age"`
	}
	if err := execCLIRPC(ctx, cfg, &ping, "ping", "--json"); err != nil {
		return fmt.Errorf("ping: %w", err)
	}
	if !ping.Pong || !ping.SpaceAge {
		return fmt.Errorf("ping mismatch: pong=%v space_age=%v", ping.Pong, ping.SpaceAge)
	}
	recordPass(cfg.stdout, &out.passed, "cli_ping", "pong=true space_age=true")
	return nil
}

func cliCheckActorsAndPerception(ctx context.Context, cfg tier2CLIConfig, out *tier2CLIOutcome) error {
	type claimData struct {
		ActorID  string  `json:"actor_id"`
		Epoch    int64   `json:"epoch"`
		Position point2D `json:"position"`
	}
	var alpha, beta claimData
	if err := execCLIRPC(ctx, cfg, &alpha, "actor", "claim", "alpha", "--json"); err != nil {
		return fmt.Errorf("actor claim alpha: %w", err)
	}
	if err := execCLIRPC(ctx, cfg, &beta, "actor", "claim", "beta", "--json"); err != nil {
		return fmt.Errorf("actor claim beta: %w", err)
	}
	if alpha.Epoch <= 0 || beta.Epoch <= 0 {
		return fmt.Errorf("invalid claimed epochs: alpha=%d beta=%d", alpha.Epoch, beta.Epoch)
	}
	out.alphaEpoch = alpha.Epoch
	out.betaEpoch = beta.Epoch
	out.alphaStartPos = alpha.Position
	out.betaStartPos = beta.Position

	var listed struct {
		Actors []struct {
			ActorID string `json:"actor_id"`
		} `json:"actors"`
	}
	if err := execCLIRPC(ctx, cfg, &listed, "actor", "list", "--json"); err != nil {
		return fmt.Errorf("actor list: %w", err)
	}
	found := map[string]bool{}
	for _, a := range listed.Actors {
		found[a.ActorID] = true
	}
	if !found["alpha"] || !found["beta"] {
		return fmt.Errorf("actor list missing alpha/beta: %+v", listed.Actors)
	}
	recordPass(cfg.stdout, &out.passed, "cli_actor_claim_and_list",
		fmt.Sprintf("alpha(e=%d) beta(e=%d) total=%d", alpha.Epoch, beta.Epoch, len(listed.Actors)))

	var ov struct {
		AsOfTick      uint64 `json:"as_of_tick"`
		Surface       string `json:"surface"`
		PlanetProfile struct {
			MineableResources []json.RawMessage `json:"mineable_resources"`
		} `json:"planet_profile"`
	}
	if err := execCLIRPC(ctx, cfg, &ov, "world", "overview", "--actor", "alpha", "--json"); err != nil {
		return fmt.Errorf("world overview: %w", err)
	}
	if ov.AsOfTick == 0 || ov.Surface != "nauvis" || len(ov.PlanetProfile.MineableResources) == 0 {
		return fmt.Errorf("world overview invalid: tick=%d surface=%q resources=%d",
			ov.AsOfTick, ov.Surface, len(ov.PlanetProfile.MineableResources))
	}
	recordPass(cfg.stdout, &out.passed, "cli_world_overview",
		fmt.Sprintf("surface=%s tick=%d resources=%d", ov.Surface, ov.AsOfTick, len(ov.PlanetProfile.MineableResources)))

	var obs struct {
		AsOfTick uint64 `json:"as_of_tick"`
		Bytes    int    `json:"bytes"`
	}
	if err := execCLIRPC(ctx, cfg, &obs, "world", "observe", "--actor", "alpha", "--radius", "24", "--max-bytes", "2048", "--json"); err != nil {
		return fmt.Errorf("world observe: %w", err)
	}
	if obs.AsOfTick == 0 || obs.Bytes > 2048 {
		return fmt.Errorf("world observe budget violation: tick=%d bytes=%d", obs.AsOfTick, obs.Bytes)
	}
	recordPass(cfg.stdout, &out.passed, "cli_world_observe", fmt.Sprintf("tick=%d bytes=%d<=2048", obs.AsOfTick, obs.Bytes))
	return nil
}

func cliCheckMovePlanAndAnnotate(ctx context.Context, cfg tier2CLIConfig, out *tier2CLIOutcome) (point2D, error) {
	var found struct {
		AsOfTick   uint64               `json:"as_of_tick"`
		Candidates []buildableCandidate `json:"candidates"`
	}
	findArgs := `{"entity_name":"stone-furnace","center":{"x":0,"y":0},"max_radius":24,"limit":12}`
	if err := execCLIRPC(ctx, cfg, &found, "bp", "plan", "--actor", "alpha", "--op", "find_buildable", "--args-json", findArgs, "--json"); err != nil {
		return point2D{}, fmt.Errorf("find_buildable: %w", err)
	}
	if len(found.Candidates) == 0 || found.AsOfTick == 0 {
		return point2D{}, fmt.Errorf("find_buildable returned no candidates (tick=%d)", found.AsOfTick)
	}
	moveSite, ghostSite := pickMoveAndGhostSites(found.Candidates, out.alphaStartPos)
	recordPass(cfg.stdout, &out.passed, "cli_find_buildable",
		fmt.Sprintf("candidates=%d move=(%.1f,%.1f) ghost=(%.1f,%.1f)", len(found.Candidates), moveSite.X, moveSite.Y, ghostSite.X, ghostSite.Y))

	mvSub, err := execCLISubmit(ctx, cfg, "actor", "move", "--actor", "alpha",
		"--epoch", strconv.FormatInt(out.alphaEpoch, 10),
		"--x", formatCoord(moveSite.X), "--y", formatCoord(moveSite.Y),
		"--wait-ms", "15000", "--json")
	if err != nil {
		return point2D{}, fmt.Errorf("actor move: %w", err)
	}
	if !mvSub.Completed {
		return point2D{}, fmt.Errorf("actor move did not complete within 15000ms")
	}

	var status struct {
		Position point2D `json:"position"`
	}
	if err := execCLIRPC(ctx, cfg, &status, "actor", "status", "--actor", "alpha", "--json"); err != nil {
		return point2D{}, fmt.Errorf("actor status: %w", err)
	}
	out.alphaCurPos = status.Position
	moved := dist2D(out.alphaCurPos, out.alphaStartPos)
	if moved <= rconMinMovedDist {
		return point2D{}, fmt.Errorf("alpha moved distance %.3f <= 0.5", moved)
	}
	recordPass(cfg.stdout, &out.passed, "cli_actor_move", fmt.Sprintf("moved=%.2f tiles to (%.2f,%.2f)", moved, status.Position.X, status.Position.Y))

	dryPayload := mustMarshalJSON(map[string]any{
		"as_of_tick": found.AsOfTick,
		"plan_id":    "e2e-cli",
		"entities":   []any{map[string]any{"name": "stone-furnace", "position": ghostSite, "direction": 0}},
	})
	var dryOut struct {
		DryRun     bool `json:"dry_run"`
		Valid      bool `json:"valid"`
		WouldPlace int  `json:"would_place"`
	}
	if err := execCLIRPC(ctx, cfg, &dryOut, "bp", "plan", "--actor", "alpha", "--op", "place_ghosts", "--dry-run", "--args-json", dryPayload, "--json"); err != nil {
		return point2D{}, fmt.Errorf("place_ghosts --dry-run: %w", err)
	}
	if !dryOut.DryRun || !dryOut.Valid || dryOut.WouldPlace != 1 {
		return point2D{}, fmt.Errorf("place_ghosts dry-run mismatch: %+v", dryOut)
	}
	recordPass(cfg.stdout, &out.passed, "cli_place_ghosts_dry_run", "valid=true would_place=1")

	var freshOv struct {
		AsOfTick uint64 `json:"as_of_tick"`
	}
	if err := execCLIRPC(ctx, cfg, &freshOv, "world", "overview", "--actor", "alpha", "--json"); err != nil {
		return point2D{}, fmt.Errorf("fresh world overview: %w", err)
	}
	realPayload := mustMarshalJSON(map[string]any{
		"as_of_tick": freshOv.AsOfTick,
		"plan_id":    "e2e-cli",
		"entities":   []any{map[string]any{"name": "stone-furnace", "position": ghostSite, "direction": 0}},
	})
	ghostSub, err := execCLISubmit(ctx, cfg, "bp", "plan", "--actor", "alpha", "--op", "place_ghosts", "--args-json", realPayload, "--json")
	if err != nil {
		return point2D{}, fmt.Errorf("place_ghosts real: %w", err)
	}
	var placed struct {
		PlacedCount int `json:"placed_count"`
	}
	if err := json.Unmarshal(ghostSub.Data, &placed); err != nil {
		return point2D{}, fmt.Errorf("decode place_ghosts result (%s): %w", string(ghostSub.Data), err)
	}
	if placed.PlacedCount != 1 {
		return point2D{}, fmt.Errorf("place_ghosts expected placed_count=1, got %s", string(ghostSub.Data))
	}
	recordPass(cfg.stdout, &out.passed, "cli_place_ghosts_real", fmt.Sprintf("placed_count=1 at (%.1f,%.1f)", ghostSite.X, ghostSite.Y))

	occArgs := mustMarshalJSON(map[string]any{"center": ghostSite, "width": 8, "height": 8})
	var occ struct {
		Width  int      `json:"width"`
		Height int      `json:"height"`
		Rows   []string `json:"rows"`
	}
	if err := execCLIRPC(ctx, cfg, &occ, "bp", "plan", "--actor", "alpha", "--op", "get_occupancy", "--args-json", occArgs, "--json"); err != nil {
		return point2D{}, fmt.Errorf("get_occupancy: %w", err)
	}
	if occ.Width != 8 || occ.Height != 8 || len(occ.Rows) != 8 {
		return point2D{}, fmt.Errorf("get_occupancy mismatch: %dx%d rows=%d", occ.Width, occ.Height, len(occ.Rows))
	}
	recordPass(cfg.stdout, &out.passed, "cli_get_occupancy", "8x8 grid valid")

	annAddArgs := mustMarshalJSON(map[string]any{"tag": "e2e-cli", "position": ghostSite, "text": "CLI_OK"})
	annAdd, err := execCLISubmit(ctx, cfg, "world", "annotate", "--actor", "alpha", "--args-json", annAddArgs, "--json")
	if err != nil {
		return point2D{}, fmt.Errorf("world annotate add: %w", err)
	}
	var addResp struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(annAdd.Data, &addResp); err != nil || addResp.Count < 1 {
		return point2D{}, fmt.Errorf("world annotate add expected count>=1, got %s", string(annAdd.Data))
	}
	annClr, err := execCLISubmit(ctx, cfg, "world", "annotate", "--actor", "alpha", "--args-json", `{"op":"clear","tag":"e2e-cli"}`, "--json")
	if err != nil {
		return point2D{}, fmt.Errorf("world annotate clear: %w", err)
	}
	var clrResp struct {
		Cleared int `json:"cleared"`
	}
	if err := json.Unmarshal(annClr.Data, &clrResp); err != nil || clrResp.Cleared < 1 {
		return point2D{}, fmt.Errorf("world annotate clear expected cleared>=1, got %s", string(annClr.Data))
	}
	recordPass(cfg.stdout, &out.passed, "cli_world_annotate", fmt.Sprintf("added=%d cleared=%d", addResp.Count, clrResp.Cleared))
	return ghostSite, nil
}

func cliCheckSafetyRedLines(ctx context.Context, cfg tier2CLIConfig, out *tier2CLIOutcome, ghostSite point2D) error {
	noItemsRes := execCLIRaw(ctx, cfg, "actor", "place", "--actor", "alpha",
		"--epoch", strconv.FormatInt(out.alphaEpoch, 10),
		"--name", "assembling-machine-3",
		"--x", formatCoord(ghostSite.X), "--y", formatCoord(ghostSite.Y), "--json")
	if err := assertCLIError(noItemsRes, 0, "NO_ITEMS", "not_happened"); err != nil {
		return fmt.Errorf("NO_ITEMS check: %w", err)
	}
	recordPass(cfg.stdout, &out.passed, "cli_zero_cheat_no_items", fmt.Sprintf("exit=%d code=NO_ITEMS effect=not_happened", noItemsRes.exitCode))

	leaseRes := execCLIRaw(ctx, cfg, "actor", "move", "--actor", "alpha", "--epoch", "999999", "--x", "1", "--y", "1", "--json")
	if err := assertCLIError(leaseRes, cliConflictExit, "LEASE_CONFLICT", "not_happened"); err != nil {
		return fmt.Errorf("LEASE_CONFLICT check: %w", err)
	}
	recordPass(cfg.stdout, &out.passed, "cli_lease_conflict", fmt.Sprintf("exit=%d code=LEASE_CONFLICT", leaseRes.exitCode))

	stopSub, err := execCLISubmit(ctx, cfg, "emergency", "stop", "--json")
	if err != nil {
		return fmt.Errorf("emergency stop: %w", err)
	}
	var stopState struct {
		EmergencyStopped bool `json:"emergency_stopped"`
	}
	if err := json.Unmarshal(stopSub.Data, &stopState); err != nil || !stopState.EmergencyStopped {
		return fmt.Errorf("emergency stop expected emergency_stopped=true, got %s", string(stopSub.Data))
	}

	blockedRes := execCLIRaw(ctx, cfg, "actor", "move", "--actor", "alpha",
		"--epoch", strconv.FormatInt(out.alphaEpoch, 10), "--x", "1", "--y", "1", "--json")
	if err := assertCLIError(blockedRes, 0, "EMERGENCY_STOPPED", "not_happened"); err != nil {
		return fmt.Errorf("EMERGENCY_STOPPED check: %w", err)
	}

	resetSub, err := execCLISubmit(ctx, cfg, "emergency", "reset", "--json")
	if err != nil {
		return fmt.Errorf("emergency reset: %w", err)
	}
	var resetState struct {
		EmergencyStopped bool `json:"emergency_stopped"`
	}
	if err := json.Unmarshal(resetSub.Data, &resetState); err != nil || resetState.EmergencyStopped {
		return fmt.Errorf("emergency reset expected emergency_stopped=false, got %s", string(resetSub.Data))
	}
	recordPass(cfg.stdout, &out.passed, "cli_emergency_stop_and_reset", "stopped=true -> EMERGENCY_STOPPED -> reset=false")
	return nil
}

func cliCheckOfflineCompute(ctx context.Context, cfg tier2CLIConfig, out *tier2CLIOutcome) error {
	ratioEnv, err := execCLIOK(ctx, cfg, "calc", "ratio", "--data-file", cfg.dumpPath, "--recipe", "electronic-circuit", "--rate", "2", "--json")
	if err != nil {
		return fmt.Errorf("calc ratio: %w", err)
	}
	var ratio struct {
		Machine        string  `json:"machine"`
		MachinesNeeded float64 `json:"machines_needed"`
	}
	if err := json.Unmarshal(ratioEnv.Data, &ratio); err != nil {
		return fmt.Errorf("decode calc ratio result (%s): %w", string(ratioEnv.Data), err)
	}
	if ratio.MachinesNeeded <= 0 {
		return fmt.Errorf("calc ratio invalid result: %s", string(ratioEnv.Data))
	}
	recordPass(cfg.stdout, &out.passed, "cli_calc_ratio", fmt.Sprintf("electronic-circuit machine=%s needed=%.3f", ratio.Machine, ratio.MachinesNeeded))

	chainEnv, err := execCLIOK(ctx, cfg, "calc", "chain", "--data-file", cfg.dumpPath, "--target", "tungsten-plate", "--rate", "1", "--planet", "vulcanus", "--json")
	if err != nil {
		return fmt.Errorf("calc chain: %w", err)
	}
	var chain struct {
		Nodes []struct {
			Item    string `json:"item"`
			Machine string `json:"machine"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(chainEnv.Data, &chain); err != nil {
		return fmt.Errorf("decode calc chain result (%s): %w", string(chainEnv.Data), err)
	}
	if len(chain.Nodes) == 0 {
		return fmt.Errorf("calc chain empty: %s", string(chainEnv.Data))
	}
	matched := false
	for _, n := range chain.Nodes {
		if n.Machine == "foundry" || n.Item == "tungsten-plate" {
			matched = true
			break
		}
	}
	if !matched {
		return fmt.Errorf("calc chain missing foundry/tungsten-plate: %+v", chain.Nodes)
	}
	recordPass(cfg.stdout, &out.passed, "cli_calc_chain_vulcanus", fmt.Sprintf("tungsten-plate nodes=%d", len(chain.Nodes)))

	bpStr, err := encodeSampleBlueprint()
	if err != nil {
		return err
	}
	bpEnv, err := execCLIOK(ctx, cfg, "bp", "inspect", "--data-file", cfg.dumpPath, "--string", bpStr, "--json")
	if err != nil {
		return fmt.Errorf("bp inspect: %w", err)
	}
	var bpSummary struct {
		EntityCount int `json:"entity_count"`
	}
	if err := json.Unmarshal(bpEnv.Data, &bpSummary); err != nil {
		return fmt.Errorf("decode bp inspect result (%s): %w", string(bpEnv.Data), err)
	}
	if bpSummary.EntityCount != 1 {
		return fmt.Errorf("bp inspect expected entity_count=1, got %s", string(bpEnv.Data))
	}
	recordPass(cfg.stdout, &out.passed, "cli_bp_inspect", "entity_count=1")
	return nil
}
