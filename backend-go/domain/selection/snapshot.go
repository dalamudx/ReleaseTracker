// Package selection validates persisted selection evidence without authorizing writes.
package selection

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Hash implements json.dumps(sort_keys=True) for the 1.1.19 source and target shapes.
// These models contain only strings, integers, booleans, null, objects and lists.
func Hash(v any) (string, error) {
	var w strings.Builder
	if err := encode(&w, v); err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(w.String()))
	return hex.EncodeToString(sum[:]), nil
}
func quote(w *strings.Builder, s string) {
	w.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '\\':
			w.WriteByte('\\')
			w.WriteRune(r)
		case '\b':
			w.WriteString(`\b`)
		case '\t':
			w.WriteString(`\t`)
		case '\n':
			w.WriteString(`\n`)
		case '\r':
			w.WriteString(`\r`)
		case '\f':
			w.WriteString(`\f`)
		default:
			if r >= 32 && r < 127 {
				w.WriteByte(byte(r))
			} else if r <= 0xffff {
				fmt.Fprintf(w, `\u%04x`, r)
			} else {
				a, b := utf16.EncodeRune(r)
				fmt.Fprintf(w, `\u%04x\u%04x`, a, b)
			}
		}
	}
	w.WriteByte('"')
}
func encode(w *strings.Builder, v any) error {
	switch x := v.(type) {
	case nil:
		w.WriteString("null")
	case string:
		quote(w, x)
	case bool:
		w.WriteString(strconv.FormatBool(x))
	case int:
		w.WriteString(strconv.Itoa(x))
	case int64:
		w.WriteString(strconv.FormatInt(x, 10))
	case json.Number:
		n, err := x.Int64()
		if err != nil {
			return fmt.Errorf("invalid selection integer")
		}
		w.WriteString(strconv.FormatInt(n, 10))
	case []any:
		w.WriteByte('[')
		for i, a := range x {
			if i > 0 {
				w.WriteString(", ")
			}
			if err := encode(w, a); err != nil {
				return err
			}
		}
		w.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		w.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				w.WriteString(", ")
			}
			quote(w, k)
			w.WriteString(": ")
			if err := encode(w, x[k]); err != nil {
				return err
			}
		}
		w.WriteByte('}')
	default:
		return fmt.Errorf("unsupported selection value")
	}
	return nil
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
