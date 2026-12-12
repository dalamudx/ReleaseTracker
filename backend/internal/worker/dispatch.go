// Package worker wakes durable work; it does not own the truth about task completion.
package worker

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/schedule"
	"github.com/dalamudx/ReleaseTracker/backend/domain/task"
	"github.com/dalamudx/ReleaseTracker/backend/internal/diagnostic"
)

const lease = time.Minute

type Store interface {
	WorkerPolicy(context.Context) (schedule.Policy, error)
	RecoverExpired(context.Context, bool) (int64, error)
	Claim(context.Context, string, time.Duration, int) (*task.Claim, error)
	Heartbeat(context.Context, task.Claim, time.Duration) (bool, error)
	Wakeups() <-chan struct{}
}
type Handler func(context.Context, task.Claim) error

// Run must have exclusive startup ownership, established by the handoff gate. Cancelling stop
// closes admission and drains handlers; it is not proof an in-flight remote write failed.
func Run(stop context.Context, store Store, handlers map[string]Handler) error {
	if e := stop.Err(); e != nil {
		return e
	}
	if _, e := store.RecoverExpired(stop, true); e != nil {
		return e
	}
	p, e := store.WorkerPolicy(stop)
	if e != nil {
		return e
	}
	if !valid(p) {
		return errors.New("invalid worker policy")
	}
	timer := time.NewTimer(p.Poll)
	defer timer.Stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	var mu sync.Mutex
	active := map[string]int{}
	for {
		select {
		case <-stop.Done():
			return nil
		case <-timer.C:
		case <-store.Wakeups():
		}
		if stop.Err() != nil {
			return nil
		}
		p, e = store.WorkerPolicy(stop)
		if e == nil && !valid(p) {
			e = errors.New("invalid worker policy")
		}
		if e != nil {
			if stop.Err() != nil {
				return nil
			}
			return e
		}
		if _, e = store.RecoverExpired(stop, false); e != nil {
			if stop.Err() != nil {
				return nil
			}
			return e
		}
		for _, kind := range []string{"fetch", "deploy", "recover"} {
			handler := handlers[kind]
			if handler == nil {
				continue
			}
			mu.Lock()
			n := active[kind]
			mu.Unlock()
			capacity := p.Mutations
			if kind == "fetch" {
				capacity = 3
			}
			for i := n; i < capacity; i++ {
				if stop.Err() != nil {
					return nil
				}
				c, e := store.Claim(stop, kind, lease, p.Mutations)
				if e != nil {
					if stop.Err() != nil {
						return nil
					}
					return e
				}
				if c == nil {
					break
				}
				mu.Lock()
				active[kind]++
				mu.Unlock()
				wg.Go(func() {
					defer func() { mu.Lock(); active[kind]--; mu.Unlock() }()
					runClaim(context.WithoutCancel(stop), store, *c, handler)
				})
			}
		}
		timer.Reset(p.Poll)
	}
}
func valid(p schedule.Policy) bool {
	return p.Poll >= time.Second && p.Poll <= time.Minute && p.Mutations >= 1 && p.Mutations <= 3
}
func runClaim(parent context.Context, store Store, c task.Claim, h Handler) {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(lease / 4)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				beat, finish := context.WithTimeout(ctx, lease/4)
				ok, e := store.Heartbeat(beat, c, lease)
				finish()
				if e != nil || !ok {
					cancel()
					return
				}
			}
		}
	}()
	defer func() { cancel(); <-done }()
	if e := h(ctx, c); e != nil && ctx.Err() == nil {
		diagnostic.Logger(ctx).Error("task worker interrupted", "task_id", c.ID, "code", "worker_interrupted")
	}
}
