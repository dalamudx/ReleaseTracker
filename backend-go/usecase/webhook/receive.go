// Package webhook owns inbound request admission. Only accepted receipts can schedule a fetch.
package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	w "github.com/dalamudx/ReleaseTracker/backend-go/domain/webhook"
	"io"
	"sync"
	"time"
	"unicode/utf8"
)

type Hook struct {
	ID, Provider, Mode string
	Generation         int64
	Secret             []byte `json:"-"`
}
type Receipt struct {
	ID     int64   `json:"id"`
	State  string  `json:"state"`
	Reason *string `json:"reason,omitempty"`
}
type Store interface {
	RepositoryHook(context.Context, string) (Hook, error)
	RecordDelivery(context.Context, Hook, string, string, w.Event, time.Time) (Receipt, error)
}

var Missing = errors.New("Webhook not found")
var Limited = errors.New("Webhook rate limit exceeded")
var Signature = errors.New("Invalid webhook signature")
var Invalid = errors.New("Invalid JSON payload")
var ObjectRequired = errors.New("Payload must be an object")
var Mismatch = errors.New("Repository does not match this webhook")
var Conflict = errors.New("Delivery identity conflict")
var Changed = errors.New("Webhook configuration changed")
var Full = errors.New("Webhook queue is full")

type Receiver struct {
	Store   Store
	mu      sync.Mutex
	hits    map[string][]time.Time
	cleanup time.Time
}

func (r *Receiver) allow(key string, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.hits == nil {
		r.hits = make(map[string][]time.Time)
	}
	cut := now.Add(-time.Minute)
	if !now.Before(r.cleanup) {
		for k, t := range r.hits {
			if !t[len(t)-1].After(cut) {
				delete(r.hits, k)
			}
		}
		r.cleanup = now.Add(time.Minute)
	}
	t := r.hits[key]
	for len(t) > 0 && !t[0].After(cut) {
		t = t[1:]
	}
	if len(t) >= 120 {
		return false
	}
	r.hits[key] = append(t, now)
	return true
}
func (r *Receiver) Receive(ctx context.Context, id string, header func(string) string, body []byte) (Receipt, error) {
	var none Receipt
	h, e := r.Store.RepositoryHook(ctx, id)
	if e != nil {
		return none, e
	}
	if !r.allow(id, time.Now()) {
		return none, Limited
	}
	now := time.Now()
	if !w.Verify(h.Provider, h.Mode, h.Secret, header, body, now) {
		return none, Signature
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var v any
	if !utf8.Valid(body) || dec.Decode(&v) != nil || dec.Decode(new(any)) != io.EOF {
		return none, Invalid
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return none, ObjectRequired
	}
	digest := w.Digest(body)
	return r.Store.RecordDelivery(ctx, h, w.DeliveryKey(h.Provider, header, digest), digest, w.EventFrom(h.Provider, header, obj), now)
}
