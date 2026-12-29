package mcp

import (
	"context"
	"fmt"

	"eucli-factorio-agent/internal/protocol"
)

func (s *Server) handleActorSay(ctx context.Context, args map[string]any) ToolCallResult {
	actorID, err := s.resolveActorForWrite(argString(args, "actor_id"))
	if err != nil {
		return s.errResult(err)
	}
	message := argString(args, "message")
	if message == "" {
		return s.errResult(invalidArgRPCError("actor_say 需要非空 message"))
	}

	modArgs := map[string]any{
		"message": message,
	}
	scope := argString(args, "scope")
	if scope != "" {
		switch scope {
		case "force", "global", "player":
			modArgs["scope"] = scope
		default:
			return s.errResult(invalidArgRPCError(fmt.Sprintf("actor_say 的 scope 必须为 force、global 或 player，收到 %q", scope)))
		}
	}
	targetPlayer := argString(args, "target_player")
	if scope == "player" && targetPlayer == "" {
		return s.errResult(invalidArgRPCError("actor_say 当 scope=player 时需要非空 target_player"))
	}
	if targetPlayer != "" {
		modArgs["target_player"] = targetPlayer
	}

	if bubble, ok, berr := argBool(args, "bubble"); berr != nil {
		return s.errResult(berr)
	} else if ok {
		modArgs["bubble"] = bubble
	}
	if ticks, ok, terr := argInt(args, "bubble_ticks"); terr != nil {
		return s.errResult(terr)
	} else if ok {
		if ticks < 1 {
			return s.errResult(invalidArgRPCError("actor_say 的 bubble_ticks 必须 >= 1"))
		}
		modArgs["bubble_ticks"] = ticks
	}

	return s.submitAction(ctx, actorID, argString(args, "request_id"), protocol.ActionActorSay, modArgs, 0)
}
