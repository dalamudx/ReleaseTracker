// Package tasklist defines the public queue listing. Lease and dedupe material are never public.
package tasklist

import (
	"context"
	"encoding/json"
)

type Filter struct {
	Limit, Offset         int64
	Before                *int64
	State, Kind, Category *string
	Search                string
	IncludeTotal          bool
}
type Item struct {
	ID              int64                      `json:"id"`
	Kind            string                     `json:"kind"`
	Label           string                     `json:"target_label"`
	State           string                     `json:"state"`
	MaxRetries      int                        `json:"max_retries"`
	Attempts        int                        `json:"attempts"`
	DueAt           float64                    `json:"due_at"`
	CreatedAt       float64                    `json:"created_at"`
	UpdatedAt       float64                    `json:"updated_at"`
	ErrorCode       *string                    `json:"error_code"`
	Message         *string                    `json:"message"`
	Result          json.RawMessage            `json:"result"`
	ClearedAt       *float64                   `json:"cleared_at"`
	ApprovalPending bool                       `json:"approval_pending"`
	Target          map[string]json.RawMessage `json:"target"`

	CanRunNow         bool     `json:"can_run_now,omitempty"`
	RunNowRequestedAt *float64 `json:"run_now_requested_at,omitempty"`
	RunNowRequestedBy *string  `json:"run_now_requested_by,omitempty"`
	FailureStatus     string   `json:"failure_status,omitempty"`
}
type Detail struct {
	Item
	AttemptHistory json.RawMessage `json:"attempt_history"`
	Triggers       json.RawMessage `json:"triggers"`
	Blockers       json.RawMessage `json:"blockers"`
}
type Reader interface {
	ListTasks(context.Context, Filter) ([]Item, int, error)
	TaskDetail(context.Context, int64) (*Detail, error)
}
