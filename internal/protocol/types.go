package protocol

import "encoding/json"

// ProtocolVersion is the wire schema version shared by the Lua mod, CLI, and MCP server.
const ProtocolVersion = 1

// Canonical RPC action names shared between Go tools and mod/eucli-factorio-agent.
const (
	// Control / transport / health
	ActionPing        = "ping"
	ActionVersion     = "version"
	ActionHeartbeat   = "heartbeat"
	ActionChunkPut    = "chunk_put"
	ActionChunkCommit = "chunk_commit"
	ActionChunkGet    = "chunk_get"
	ActionEventsPoll  = "events_poll"
	ActionEventsSum   = "events_summary"
	ActionEmergStop   = "emergency_stop"
	ActionEmergReset  = "emergency_reset"

	// Actor lifecycle & session lease (3)
	ActionActorList    = "actor_list"
	ActionActorClaim   = "actor_claim"
	ActionActorRelease = "actor_release"
	ActionActorStatus  = "actor_status"

	// Orthogonal world perception & dual-mode visual snapshots (5)
	ActionWorldOverview    = "world_overview"
	ActionWorldObserve     = "world_observe"
	ActionEntityInspect    = "entity_inspect"
	ActionWorldVisualScene = "world_visual_scene"
	ActionWorldScreenshot  = "world_screenshot"

	// Zero-cheat physical execution & task lifecycle (6 + task controls)
	ActionActorMove      = "actor_move"
	ActionActorMine      = "actor_mine"
	ActionActorCraft     = "actor_craft"
	ActionActorPlace     = "actor_place"
	ActionActorTransfer  = "actor_transfer"
	ActionActorConfigure = "actor_configure"
	ActionActorConstruct = "actor_construct"
	ActionActorRepair    = "actor_repair"
	ActionActorVehicle   = "actor_vehicle"
	ActionSpaceTravel    = "space_travel"
	ActionActorSay       = "actor_say"
	ActionQueueSubmit    = "queue_submit"
	ActionTaskStatus     = "task_status"
	ActionTaskCancel     = "task_cancel"

	// Blueprint & zero-destruction ghost planning (2)
	ActionBlueprintPlan = "blueprint_plan"
	ActionWorldAnnotate = "world_annotate"
)

// ErrorEffect describes whether a failed operation could have mutated game state.
type ErrorEffect string

const (
	EffectNotHappened ErrorEffect = "not_happened"
	EffectUnknown     ErrorEffect = "unknown"
	EffectPartial     ErrorEffect = "partial"
)

// Request is the canonical JSON payload sent to `/efa <json>` or `remote.call`.
type Request struct {
	Version int            `json:"v"`
	RID     string         `json:"rid"`
	ActorID string         `json:"actor_id,omitempty"`
	Epoch   int64          `json:"epoch,omitempty"`
	Action  string         `json:"action"`
	Args    map[string]any `json:"args,omitempty"`
}

// RPCError carries structured failure semantics, side-effect guarantees, and recovery hints.
type RPCError struct {
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	Effect    ErrorEffect    `json:"effect"`
	Retriable bool           `json:"retriable"`
	Details   map[string]any `json:"details,omitempty"`
	Hint      string         `json:"hint,omitempty"`
}

// Response is the canonical JSON response returned by the Factorio mod.
type Response struct {
	Version int             `json:"v"`
	RID     string          `json:"rid"`
	OK      bool            `json:"ok"`
	Tick    uint64          `json:"tick"`
	Data    json.RawMessage `json:"data,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// ActorLease identifies the active actor and monotonic epoch fence.
type ActorLease struct {
	ActorID string `json:"actor_id"`
	Epoch   int64  `json:"epoch"`
}

// TaskReceipt represents the live status of a physical long-running action inside the mod.
type TaskReceipt struct {
	TaskID           string         `json:"task_id"`
	RID              string         `json:"rid,omitempty"`
	ActorID          string         `json:"actor_id"`
	Action           string         `json:"action"`
	Status           string         `json:"status"` // queued | running | completed | failed | cancelled | paused
	StartedTick      uint64         `json:"started_tick,omitempty"`
	UpdatedTick      uint64         `json:"updated_tick,omitempty"`
	ObservedProgress map[string]any `json:"observed_progress,omitempty"`
	Result           map[string]any `json:"result,omitempty"`
	Error            *RPCError      `json:"error,omitempty"`
}
