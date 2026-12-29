package protocol

import (
	"fmt"

	"eucli-factorio-agent/internal/exitcode"
)

// Canonical machine error codes returned across mod, RCON bridge, CLI, and MCP.
const (
	ErrInvalidArgument   = "INVALID_ARGUMENT"
	ErrUnknownAction     = "UNKNOWN_ACTION"
	ErrActorNotFound     = "ACTOR_NOT_FOUND"
	ErrLeaseConflict     = "LEASE_CONFLICT"
	ErrVersionConflict   = "VERSION_CONFLICT"
	ErrIdempotencyClash  = "IDEMPOTENCY_CLASH"
	ErrEmergencyStopped  = "EMERGENCY_STOPPED"
	ErrOutOfReach        = "OUT_OF_REACH"
	ErrNoItems           = "NO_ITEMS"
	ErrCollision         = "COLLISION"
	ErrNotCharted        = "NOT_CHARTED"
	ErrNoPath            = "NO_PATH"
	ErrForbiddenTarget   = "FORBIDDEN_TARGET"
	ErrStaleState        = "STALE_STATE"
	ErrRateLimited       = "RATE_LIMITED"
	ErrUnauthorized      = "UNAUTHORIZED"
	ErrRCONUnreachable   = "RCON_UNREACHABLE"
	ErrRCONTimeout       = "RCON_TIMEOUT"
	ErrUncertain         = "UNCERTAIN"
	ErrNativeUnavailable = "NATIVE_SCREENSHOT_UNAVAILABLE"
	ErrInternal          = "INTERNAL_ERROR"
)

// ToAppError maps a mod RPCError into a semantic CLI exitcode.AppError.
func (e *RPCError) ToAppError() *exitcode.AppError {
	if e == nil {
		return nil
	}
	code := mapErrorToExitCode(e.Code)
	appErr := exitcode.New(code, e.Code, e.Message).
		WithDetail("effect", string(e.Effect)).
		WithDetail("retriable", e.Retriable)
	if e.Hint != "" {
		appErr = appErr.WithDetail("hint", e.Hint)
	}
	for k, v := range e.Details {
		appErr = appErr.WithDetail(k, v)
	}
	return appErr
}

func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("[%s] %s (effect=%s)", e.Code, e.Message, e.Effect)
}

func mapErrorToExitCode(code string) int {
	switch code {
	case ErrInvalidArgument, ErrUnknownAction:
		return exitcode.InvalidArgument
	case ErrRCONUnreachable, ErrRCONTimeout, ErrUnauthorized:
		return exitcode.SourceFailed
	case ErrActorNotFound:
		return exitcode.NotFound
	case ErrLeaseConflict, ErrVersionConflict, ErrIdempotencyClash, ErrStaleState, ErrUncertain:
		return exitcode.Conflict
	case ErrEmergencyStopped, ErrOutOfReach, ErrNoItems, ErrCollision, ErrNotCharted, ErrNoPath, ErrForbiddenTarget, ErrRateLimited, ErrNativeUnavailable:
		return exitcode.SourceFailed
	default:
		return exitcode.Internal
	}
}
