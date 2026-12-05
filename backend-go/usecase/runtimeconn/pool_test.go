package runtimeconn

import (
	"context"
	"errors"
	domain "github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"sync/atomic"
	"testing"
	"time"
)

type lookup func(context.Context, int64) (domain.Material, error)

func (f lookup) RuntimeMaterial(ctx context.Context, id int64) (domain.Material, error) {
	return f(ctx, id)
}

type fake struct {
	closed atomic.Int32
	err    error
}

func (f *fake) Close() error { f.closed.Add(1); return f.err }
func TestRotationAndCancellation(t *testing.T) {
	var generation atomic.Int64
	var opens atomic.Int32
	var disable atomic.Bool
	p := New(lookup(func(ctx context.Context, id int64) (domain.Material, error) {
		if disable.Load() {
			return domain.Material{}, domain.ErrDisabled
		}
		return domain.Material{ID: id, Kind: "docker", Secrets: map[string]any{"revision": generation.Load()}}, nil
	}), func(domain.Material) (*fake, error) { opens.Add(1); return new(fake), nil })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	run := make(chan *fake, 1)
	done := make(chan error, 1)
	finish := make(chan struct{})
	go func() {
		done <- p.Use(ctx, 1, 2, func(ctx context.Context, f *fake) error { run <- f; <-finish; return ctx.Err() })
	}()
	first := <-run
	var second *fake
	borrow := func(ctx context.Context, f *fake) error { second = f; return nil }
	if e := p.Use(ctx, 1, 2, borrow); e != nil || second != first {
		t.Fatal(e)
	}
	cancel()
	generation.Add(1)
	if e := p.Use(t.Context(), 1, 2, borrow); e != nil || second == first || first.closed.Load() != 0 {
		t.Fatal("premature close", e)
	}
	disable.Store(true)
	if e := p.Use(t.Context(), 1, 2, borrow); !errors.Is(e, domain.ErrDisabled) || second.closed.Load() != 1 {
		t.Fatal(e)
	}
	timed, stop := context.WithCancel(t.Context())
	stop()
	if e := p.Shutdown(timed); !errors.Is(e, context.Canceled) || first.closed.Load() != 0 {
		t.Fatal(e)
	}
	if e := p.Use(t.Context(), 1, 2, borrow); e != ErrStopped {
		t.Fatal(e)
	}
	close(finish)
	if e := <-done; !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if e := p.Shutdown(t.Context()); e != nil || first.closed.Load() != 1 || opens.Load() != 2 {
		t.Fatal(e, opens.Load())
	}
}
func TestRetireDuringLoad(t *testing.T) {
	entered, finish := make(chan struct{}), make(chan struct{})
	p := New(lookup(func(ctx context.Context, id int64) (domain.Material, error) {
		close(entered)
		<-finish
		return domain.Material{ID: id}, nil
	}), func(domain.Material) (*fake, error) { t.Fatal("retired material opened"); return nil, nil })
	done := make(chan error, 1)
	go func() { done <- p.Use(t.Context(), 3, 4, func(context.Context, *fake) error { return nil }) }()
	<-entered
	ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond*10)
	defer cancel()
	if e := p.Use(ctx, 3, 4, func(context.Context, *fake) error { return nil }); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	p.Retire(3)
	close(finish)
	if e := <-done; e != ErrRetired {
		t.Fatal(e)
	}
	if e := p.Shutdown(t.Context()); e != nil {
		t.Fatal(e)
	}
}
func TestRebindAndCloseError(t *testing.T) {
	p := New(lookup(func(ctx context.Context, id int64) (domain.Material, error) { return domain.Material{ID: id}, nil }), func(domain.Material) (*fake, error) { return &fake{err: errors.New("private sdk detail")}, nil })
	var previous *fake
	for _, id := range []int64{10, 11} {
		e := p.Use(t.Context(), 1, id, func(ctx context.Context, f *fake) error {
			if previous != nil && (previous == f || previous.closed.Load() != 1) {
				t.Fatal("connection rebind reused client")
			}
			previous = f
			return nil
		})
		if e != nil {
			t.Fatal(e)
		}
	}
	if e := p.Shutdown(t.Context()); e != ErrClose || previous.closed.Load() != 1 {
		t.Fatal(e)
	}
}
