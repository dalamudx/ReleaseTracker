// Package fetch executes one admitted version check. Worker retries and SQLite transactions stay outside source I/O.
package fetch

import (
	"context"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend/domain/selection"
	"github.com/dalamudx/ReleaseTracker/backend/domain/task"
	"time"
)

type Channel struct {
	Name, Key, Type, Include, Exclude string
	Enabled                           bool
}

// Alias pointers are ordered by normalized alias, as in the released source ledger.
type AliasPointer struct {
	Tag, Digest                  string
	Pushed, Registered, Modified *time.Time
}
type Input struct {
	ID              int64
	Tracker         string
	Source          discovery.Source
	Channels        []Channel
	History         []selection.Candidate
	PriorityAliases []string
	ObservedAt      map[string]string
	Pointers        []AliasPointer
}

// Items is the fresh inventory. Observed includes eligible retained history, which does not count toward Filtered.
type Batch struct {
	Items, Observed []selection.Candidate
	Listed          []string
	Filtered        int
}
type Failure struct {
	Code       string
	Retryable  bool
	RetryAfter time.Duration
	Upstream   *discovery.UpstreamError
}
type Result struct {
	Batch   Batch
	Failure *Failure
	Warning bool
}
type Session interface {
	Next(context.Context) (*Input, error)
	Record(context.Context, Result) error
	Complete(context.Context) (task.FetchOutcome, error)
}
type Store interface {
	BeginFetch(context.Context, task.Claim) (Session, error)
}
type Reader func(context.Context, Input) (Result, error)

// A classified source failure does not skip siblings; cancellation or a storage error terminates the attempt.
func Execute(store Store, read Reader) func(context.Context, task.Claim) (task.FetchOutcome, error) {
	return func(ctx context.Context, c task.Claim) (task.FetchOutcome, error) {
		var empty task.FetchOutcome
		if read == nil || store == nil {
			return empty, errors.New("missing fetch dependencies")
		}
		session, err := store.BeginFetch(ctx, c)
		if err != nil {
			return empty, err
		}
		for {
			if err = ctx.Err(); err != nil {
				return empty, err
			}
			input, e := session.Next(ctx)
			if e != nil {
				return empty, e
			}
			if input == nil {
				return session.Complete(ctx)
			}
			r, e := read(ctx, *input)
			if e != nil {
				return empty, e
			}
			if err = ctx.Err(); err != nil {
				return empty, err
			}
			if err = session.Record(ctx, r); err != nil {
				return empty, err
			}
		}
	}
}
