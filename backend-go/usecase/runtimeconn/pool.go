// Package runtimeconn borrows adapters for entire runtime operations, never individual HTTP requests.
package runtimeconn

import (
	"context"
	"errors"
	domain "github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"io"
	"sync"
)

var ErrStopped = errors.New("runtime_pool_stopped")
var ErrRetired = errors.New("runtime_connection_retired")
var ErrOpen = errors.New("runtime_client_open_failed")
var ErrClose = errors.New("runtime_client_close_failed")

type Store interface {
	RuntimeMaterial(context.Context, int64) (domain.Material, error)
}
type entry[T io.Closer] struct {
	client     T
	connection int64
	key        [32]byte
	refs       int
	retired    bool
}
type slot[T io.Closer] struct {
	entry   *entry[T]
	loading chan struct{}
}
type Pool[T io.Closer] struct {
	store    Store
	open     func(domain.Material) (T, error)
	mu       sync.Mutex
	slots    map[int64]*slot[T]
	closed   bool
	drained  chan struct{}
	work     sync.WaitGroup
	closeErr error
}

func New[T io.Closer](store Store, open func(domain.Material) (T, error)) *Pool[T] {
	return &Pool[T]{store: store, open: open, slots: map[int64]*slot[T]{}, drained: make(chan struct{})}
}

// The constructor must be local (no remote reads); operations and closes never hold the pool mutex.
func (p *Pool[T]) Use(ctx context.Context, executor, connection int64, fn func(context.Context, T) error) error {
	return p.borrow(ctx, executor, connection, nil, fn)
}

// UseReviewed refuses a client whose live credentials or routing differ from the task's inputs.
func (p *Pool[T]) UseReviewed(ctx context.Context, executor int64, m domain.Material, fn func(context.Context, T) error) error {
	key, err := m.Fingerprint()
	if err != nil {
		return err
	}
	return p.borrow(ctx, executor, m.ID, &key, fn)
}

func (p *Pool[T]) borrow(ctx context.Context, executor, connection int64, expected *[32]byte, fn func(context.Context, T) error) error {
	if executor <= 0 || connection <= 0 || fn == nil {
		return domain.ErrMaterial
	}
	for {
		if e := ctx.Err(); e != nil {
			return e
		}
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return ErrStopped
		}
		s := p.slots[executor]
		if s == nil {
			s = &slot[T]{}
			p.slots[executor] = s
		}
		if wait := s.loading; wait != nil {
			p.mu.Unlock()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-wait:
				continue
			}
		}
		s.loading = make(chan struct{})
		p.work.Add(1)
		p.mu.Unlock()
		return p.use(ctx, executor, connection, s, expected, fn)
	}
}
func (p *Pool[T]) use(ctx context.Context, id, connection int64, s *slot[T], expected *[32]byte, fn func(context.Context, T) error) error {
	defer p.work.Done()
	m, err := p.store.RuntimeMaterial(ctx, connection)
	var key [32]byte
	if err == nil {
		if m.ID != connection {
			err = domain.ErrMaterial
		} else {
			key, err = m.Fingerprint()
		}
	}
	p.mu.Lock()
	if p.closed {
		err = ErrStopped
	} else if p.slots[id] != s {
		err = ErrRetired
	}
	var dispose *entry[T]
	var selected *entry[T]
	if err == nil {
		selected = s.entry
		if selected == nil || selected.key != key || selected.connection != connection {
			var client T
			client, err = p.open(m)
			if err == nil {
				dispose = p.detach(s)
				selected = &entry[T]{client: client, connection: connection, key: key}
				s.entry = selected
			} else {
				err = ErrOpen
			}
		}
	}
	if err != nil && p.slots[id] == s {
		dispose = p.detach(s)
		delete(p.slots, id)
	}
	if err == nil {
		selected.refs++
	}
	close(s.loading)
	s.loading = nil
	p.mu.Unlock()
	p.close(dispose)
	if err != nil {
		return err
	}
	defer p.release(selected)
	if e := ctx.Err(); e != nil {
		return e
	}
	if expected != nil && *expected != selected.key {
		return ErrRetired
	}
	return fn(ctx, selected.client)
}

// Called under the mutex. Exactly one caller receives the detached client to close.
func (p *Pool[T]) detach(s *slot[T]) *entry[T] {
	v := s.entry
	s.entry = nil
	if v != nil {
		v.retired = true
		if v.refs == 0 {
			return v
		}
	}
	return nil
}
func (p *Pool[T]) close(v *entry[T]) {
	if v != nil && v.client.Close() != nil {
		p.mu.Lock()
		p.closeErr = ErrClose
		p.mu.Unlock()
	}
}
func (p *Pool[T]) release(v *entry[T]) {
	p.mu.Lock()
	v.refs--
	closeNow := v.refs == 0 && v.retired
	p.mu.Unlock()
	if closeNow {
		p.close(v)
	}
}
func (p *Pool[T]) Retire(executor int64) {
	p.mu.Lock()
	s := p.slots[executor]
	if s == nil {
		p.mu.Unlock()
		return
	}
	delete(p.slots, executor)
	v := p.detach(s)
	p.work.Add(1)
	p.mu.Unlock()
	defer p.work.Done()
	p.close(v)
}

// Cancellation bounds only the caller's wait. Retirement and the final close still drain.
func (p *Pool[T]) Shutdown(ctx context.Context) error {
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		var pending []*entry[T]
		for id, s := range p.slots {
			delete(p.slots, id)
			if v := p.detach(s); v != nil {
				pending = append(pending, v)
			}
		}
		go func() {
			for _, v := range pending {
				p.close(v)
			}
			p.work.Wait()
			close(p.drained)
		}()
	}
	p.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-p.drained:
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.closeErr
	}
}
