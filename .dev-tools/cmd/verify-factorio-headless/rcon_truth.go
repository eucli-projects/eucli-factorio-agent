package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
)

type point2D struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

func dist2D(a, b point2D) float64 {
	return math.Hypot(a.X-b.X, a.Y-b.Y)
}

type truthCharacter struct {
	UnitNumber uint64  `json:"unit_number"`
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	Force      string  `json:"force"`
}

type truthGhost struct {
	GhostName string  `json:"ghost_name"`
	X         float64 `json:"x"`
	Y         float64 `json:"y"`
}

type engineTruthSnapshot struct {
	Tick       uint64                   `json:"tick"`
	CheatMode  bool                     `json:"cheat_mode"`
	Characters luaSlice[truthCharacter] `json:"characters"`
	Ghosts     luaSlice[truthGhost]     `json:"ghosts"`
}

func verifyEngineTruth(ctx context.Context, client *rconProbeClient, expectedStart map[string]point2D, minTick uint64, stdout io.Writer) (int, error) {
	listResp, err := client.ExecEFA(ctx, map[string]any{"v": 1, "rid": "probe-truth-actors", "action": "actor_list"})
	if err != nil {
		return 0, fmt.Errorf("independent actor_list failed: %w", err)
	}
	if !listResp.OK {
		return 0, fmt.Errorf("independent actor_list returned ok=false")
	}
	var listData struct {
		Actors []struct {
			ActorID    string  `json:"actor_id"`
			UnitNumber uint64  `json:"unit_number"`
			Alive      bool    `json:"alive"`
			Position   point2D `json:"position"`
		} `json:"actors"`
	}
	if err := json.Unmarshal(listResp.Data, &listData); err != nil {
		return 0, fmt.Errorf("decode actor_list: %w", err)
	}

	const truthLua = `local s=game.surfaces["nauvis"] local chars={} for _,e in pairs(s.find_entities_filtered({name="character"})) do if e.valid and e.player==nil then chars[#chars+1]={unit_number=e.unit_number,x=e.position.x,y=e.position.y,force=e.force.name} end end local ghosts={} for _,g in pairs(s.find_entities_filtered({type="entity-ghost"})) do if g.valid then ghosts[#ghosts+1]={ghost_name=g.ghost_name,x=g.position.x,y=g.position.y} end end local cheat=false for _,p in pairs(game.players) do if p.valid and p.cheat_mode then cheat=true end end rcon.print(helpers.table_to_json({tick=game.tick,characters=chars,ghosts=ghosts,cheat_mode=cheat}))`

	var truth engineTruthSnapshot
	if err := client.ExecLuaJSON(ctx, truthLua, &truth); err != nil {
		return 0, fmt.Errorf("independent /sc engine truth query failed: %w", err)
	}

	passed := 0
	if truth.Tick <= minTick {
		return passed, fmt.Errorf("engine tick did not advance: tick=%d minTick=%d (auto_pause?)", truth.Tick, minTick)
	}
	recordPass(stdout, &passed, "rcon_truth_tick_advanced", fmt.Sprintf("tick=%d > start=%d", truth.Tick, minTick))

	if truth.CheatMode {
		return passed, fmt.Errorf("cheat_mode unexpectedly enabled on a player")
	}
	recordPass(stdout, &passed, "rcon_truth_zero_cheat_mode", "cheat_mode=false across all players")

	charByUnit := make(map[uint64]point2D, len(truth.Characters))
	for _, ch := range truth.Characters {
		if ch.UnitNumber > 0 {
			charByUnit[ch.UnitNumber] = point2D{X: ch.X, Y: ch.Y}
		}
	}
	if len(charByUnit) < len(expectedStart) {
		return passed, fmt.Errorf("expected >= %d distinct ownerless characters on nauvis, found %d", len(expectedStart), len(charByUnit))
	}

	reported := make(map[string]struct {
		unit uint64
		pos  point2D
	}, len(listData.Actors))
	for _, a := range listData.Actors {
		reported[a.ActorID] = struct {
			unit uint64
			pos  point2D
		}{unit: a.UnitNumber, pos: a.Position}
	}

	seenUnits := make(map[uint64]bool, len(expectedStart))
	for _, actorID := range []string{"alpha", "beta"} {
		startPos, want := expectedStart[actorID]
		if !want {
			continue
		}
		rep, ok := reported[actorID]
		if !ok || rep.unit == 0 {
			return passed, fmt.Errorf("actor %q missing from independent actor_list", actorID)
		}
		if seenUnits[rep.unit] {
			return passed, fmt.Errorf("duplicate character unit_number %d across actors", rep.unit)
		}
		seenUnits[rep.unit] = true
		engPos, found := charByUnit[rep.unit]
		if !found {
			return passed, fmt.Errorf("actor %q unit_number=%d not found among ownerless nauvis characters", actorID, rep.unit)
		}
		if delta := dist2D(engPos, rep.pos); delta > rconCoordTolerance {
			return passed, fmt.Errorf("actor %q engine pos (%.2f,%.2f) diverges from actor_list (%.2f,%.2f) by %.3f",
				actorID, engPos.X, engPos.Y, rep.pos.X, rep.pos.Y, delta)
		}
		moved := dist2D(engPos, startPos)
		if moved <= rconMinMovedDist {
			return passed, fmt.Errorf("actor %q did not physically move enough: start=(%.2f,%.2f) now=(%.2f,%.2f) moved=%.3f",
				actorID, startPos.X, startPos.Y, engPos.X, engPos.Y, moved)
		}
		recordPass(stdout, &passed, "rcon_truth_actor_"+actorID,
			fmt.Sprintf("unit=%d pos=(%.2f,%.2f) moved=%.2f tiles", rep.unit, engPos.X, engPos.Y, moved))
	}

	ghostFound := ""
	for _, g := range truth.Ghosts {
		if g.GhostName == "stone-furnace" || g.GhostName == "transport-belt" {
			ghostFound = fmt.Sprintf("%s@(%.1f,%.1f)", g.GhostName, g.X, g.Y)
			break
		}
	}
	if ghostFound == "" {
		return passed, fmt.Errorf("no expected entity-ghost (stone-furnace/transport-belt) found on nauvis (total ghosts=%d)", len(truth.Ghosts))
	}
	recordPass(stdout, &passed, "rcon_truth_ghost_exists", ghostFound)
	return passed, nil
}

func dumpEngineDiagnostic(ctx context.Context, client *rconProbeClient, w io.Writer) {
	if client == nil || w == nil {
		return
	}
	const diagLua = `local s=game.surfaces["nauvis"] local f=game.forces["player"] local n=0 local ch=0 for c in s.get_chunks() do n=n+1 if f.is_chunk_charted(s,{x=c.x,y=c.y}) then ch=ch+1 end end local ents=#s.find_entities_filtered({position={0,0},radius=32}) local chars={} for _,e in pairs(s.find_entities_filtered({name="character"})) do chars[#chars+1]={u=e.unit_number,f=e.force.name,x=e.position.x,y=e.position.y} end rcon.print(helpers.table_to_json({tick=game.tick,players=#game.players,chunks=n,charted=ch,c0_gen=s.is_chunk_generated({0,0}),c0_ch=f.is_chunk_charted(s,{0,0}),c0_vis=f.is_chunk_visible(s,{0,0}),ents32=ents,chars=chars,sf_hidden=f.is_surface_hidden(s)}))`
	var raw json.RawMessage
	if err := client.ExecLuaJSON(ctx, diagLua, &raw); err != nil {
		_, _ = fmt.Fprintf(w, "--- factorio tier2 engine diagnostic failed: %v ---\n", err)
		return
	}
	_, _ = fmt.Fprintf(w, "--- factorio tier2 engine diagnostic ---\n%s\n", string(raw))
}
