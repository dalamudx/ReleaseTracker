// Package task carries private worker claims. These types must never be serialized to public DTOs.
package task

import (
	"encoding/json"
	"time"
)

type Claim struct {
	ID                       int64
	Kind, Owner, ResourceKey string
	Payload, Result          json.RawMessage
	Attempts, MaxRetries     int
}
type Completion struct {
	State         string
	Code, Message *string
	Result        json.RawMessage
	DueAt         *time.Time
}
