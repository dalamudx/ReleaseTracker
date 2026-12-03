// Package selection validates persisted selection evidence without authorizing writes.
package selection

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/legacyjson"
)

// Hash implements json.dumps(sort_keys=True) for the 1.1.19 source and target shapes.
// These models contain only strings, integers, booleans, null, objects and lists.
func Hash(v any) (string, error) {
	encoded, err := legacyjson.Sorted(v, false)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(encoded))
	return hex.EncodeToString(sum[:]), nil
}

// Revision binds a selection to its rule version, configuration, channel, state and immutable target.
func Revision(configHash, key, state string, payload map[string]any) (string, error) {
	var coordinates []any
	for _, name := range []string{"version", "tag_name", "artifact_digest", "commit_sha", "chart_version", "logical_version"} {
		coordinates = append(coordinates, payload[name])
	}
	return Hash([]any{7, configHash, key, state, coordinates})
}

type Snapshot struct {
	ConfigHash, Key, State, Revision, Inventory string
	Reason                                      *string
}

// Status preserves the last observed payload for display, but a stale snapshot is never ready.
func (s Snapshot) Status(configHash string, currentInventory *string, origin string, payload map[string]any) (string, *string, error) {
	pending := "awaiting_check"
	revision, err := Revision(s.ConfigHash, s.Key, s.State, payload)
	if err != nil {
		return "", nil, err
	}
	if currentInventory == nil || s.Inventory != *currentInventory || s.ConfigHash != configHash || revision != s.Revision || (s.State == "pending" && origin == "bootstrap") {
		return "pending", &pending, nil
	}
	reason := s.Reason
	if reason != nil {
		if r, ok := legacyReasons[*reason]; ok {
			reason = &r
		}
	}
	return s.State, reason, nil
}

var legacyReasons = map[string]string{"No eligible version": "no_eligible_version", "Equivalent versions refer to different artifacts": "artifact_conflict", "Highest candidate manifest is not confirmed": "manifest_unconfirmed", "Current tag inventory must be refreshed": "awaiting_check", "Selection must be refreshed": "awaiting_check"}
