package ledger

import (
	"encoding/json"
	"time"
)

// State tracks the deterministic WAL lifecycle of a submitted write operation.
type State string

const (
	StatePrepared    State = "prepared"
	StateSubmitted   State = "submitted"
	StateCompleted   State = "completed"
	StateFailed      State = "failed"
	StateCancelled   State = "cancelled"
	StateUncertain   State = "uncertain"
	StateNotHappened State = "not_happened"
)

// Entry represents one durable idempotency record linking caller request_id to mod task_id.
type Entry struct {
	RequestID   string          `json:"request_id"`
	PayloadHash string          `json:"payload_hash"`
	ActorID     string          `json:"actor_id,omitempty"`
	Epoch       int64           `json:"epoch,omitempty"`
	Action      string          `json:"action"`
	TaskID      string          `json:"task_id,omitempty"`
	State       State           `json:"state"`
	Result      json.RawMessage `json:"result,omitempty"`
	ErrorCode   string          `json:"error_code,omitempty"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

// Store defines the crash-safe WAL idempotency ledger contract.
type Store interface {
	Prepare(entry Entry) (existing *Entry, isDuplicate bool, err error)
	MarkSubmitted(requestID, taskID string) error
	MarkFinished(requestID string, state State, result json.RawMessage, errCode string) error
	Lookup(requestID string) (*Entry, bool, error)
	ListUncertain(actorID string) ([]Entry, error)
}
