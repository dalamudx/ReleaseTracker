package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/selection"
	"github.com/dalamudx/ReleaseTracker/backend/domain/task"
	uc "github.com/dalamudx/ReleaseTracker/backend/usecase/fetch"
	"regexp"
	"slices"
	"strings"
)

// Credentials never enter retained run handles or the task payload. Only the reader gets this attempt's input.
func (q *Queue) readFetchInput(ctx context.Context, tx *sql.Tx, p fetchPayload, id int64, input *uc.Input) error {
	s, e := q.discoverySource(ctx, id, tx.QueryRowContext)
	if e != nil {
		return e
	}
	input.ID, input.Tracker, input.Source, input.PriorityAliases = id, p.Name, s, slices.Clone(p.Priority)
	var raw string
	if e = tx.QueryRowContext(ctx, `SELECT source_config FROM aggregate_tracker_sources WHERE id=?`, id).Scan(&raw); e != nil {
		return e
	}
	cols, e := channelColumns(raw, id)
	if e != nil {
		return e
	}
	for _, c := range cols {
		input.Channels = append(input.Channels, uc.Channel{Name: c.Name, Key: c.Key, Type: normalized(c.Type), Include: c.Include, Exclude: c.Exclude, Enabled: c.Enabled})
	}
	if s.Kind == "container" {
		if e = readProbeState(ctx, tx, id, input); e != nil {
			return e
		}
	}
	aliases := map[int64][]string{}
	rows, e := tx.QueryContext(ctx, `SELECT source_release_history_id,alias FROM source_release_aliases WHERE tracker_source_id=? ORDER BY source_release_history_id,last_observed_at DESC,normalized_alias`, id)
	if e != nil {
		return e
	}
	defer rows.Close()
	for rows.Next() {
		var h int64
		var alias string
		if e = rows.Scan(&h, &alias); e != nil {
			return e
		}
		aliases[h] = append(aliases[h], alias)
	}
	if e = rows.Err(); e != nil {
		return e
	}
	rows.Close()
	history, e := tx.QueryContext(ctx, auditInputRows, id)
	if e != nil {
		return e
	}
	defer history.Close()
	for history.Next() {
		h, c, e := scanAuditCandidate(history)
		if e != nil {
			return e
		}
		c.Tracker, c.Kind, c.Aliases = p.Name, s.Kind, aliases[h]
		input.History = append(input.History, c)
	}
	return history.Err()
}

func readProbeState(ctx context.Context, tx *sql.Tx, id int64, in *uc.Input) error {
	rows, err := tx.QueryContext(ctx, bootstrapPointers+`SELECT alias,last_observed_at,digest,n,c.payload FROM pointers p LEFT JOIN source_current_candidates c ON p.n=1 AND c.tracker_source_id=? AND c.tag_name=p.alias WHERE p.alias!='' ORDER BY normalized_alias,last_observed_at DESC,n`, id, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	in.ObservedAt = map[string]string{}
	for rows.Next() {
		var a, at string
		var digest *string
		var rank int
		var payload *string
		if err = rows.Scan(&a, &at, &digest, &rank, &payload); err != nil {
			return err
		}
		if at > in.ObservedAt[a] {
			in.ObservedAt[a] = at
		}
		if rank == 1 && normalized(digest) != "" {
			a := uc.AliasPointer{Tag: a, Digest: normalized(digest)}
			if payload != nil {
				var c selection.Candidate
				if err = json.Unmarshal([]byte(*payload), &c); err != nil {
					return err
				}
				if c.Tag == a.Tag && strings.EqualFold(c.Identity(), a.Digest) {
					a.Pushed, a.Registered, a.Modified = c.RegistryPushed, c.RegistryCreated, c.RegistryModified
				}
			}
			in.Pointers = append(in.Pointers, a)
		}
	}
	return rows.Err()
}

type fetchSession struct {
	q                       *Queue
	check                   fetchCheck
	runs                    []sourceRun
	failures                []sourceFailure
	sourceKey               string
	waiting, done, warnings bool
}

func (q *Queue) BeginFetch(ctx context.Context, c task.Claim) (uc.Session, error) {
	check, e := q.beginFetchCheck(ctx, c)
	if e != nil {
		return nil, e
	}
	return &fetchSession{q: q, check: check}, nil
}

var invalidSession = errors.New("invalid_fetch_session_order")

func (s *fetchSession) Next(ctx context.Context) (*uc.Input, error) {
	if s.waiting || s.done {
		return nil, invalidSession
	}
	if len(s.runs) == len(s.check.ordered) {
		return nil, nil
	}
	id := s.check.ordered[len(s.runs)]
	var input uc.Input
	r, e := s.q.startSourceRead(ctx, s.check.claim, id, &input)
	if e != nil {
		return nil, e
	}
	s.runs = append(s.runs, r)
	s.sourceKey = input.Source.Key
	s.waiting = true
	return &input, nil
}

var fetchCode = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func (s *fetchSession) Record(ctx context.Context, v uc.Result) error {
	if !s.waiting || s.done {
		return invalidSession
	}
	r := &s.runs[len(s.runs)-1]
	if f := v.Failure; f != nil {
		if !fetchCode.MatchString(f.Code) || f.RetryAfter < 0 || len(v.Batch.Items) != 0 || len(v.Batch.Observed) != 0 || v.Batch.Listed != nil || v.Batch.Filtered != 0 {
			return errors.New("invalid_failed_fetch_result")
		}
		if e := s.q.failSourceFetch(ctx, *r); e != nil {
			return e
		}
		s.failures = append(s.failures, sourceFailure{source: r.source, code: f.Code, retry: f.Retryable, after: f.RetryAfter, key: s.sourceKey, upstream: f.Upstream.Public()})
	} else {
		if e := s.q.saveSourceFetch(ctx, r, v.Batch); e != nil {
			return e
		}
		s.warnings = s.warnings || v.Warning
	}
	s.waiting = false
	return nil
}
func (s *fetchSession) Complete(ctx context.Context) (task.FetchOutcome, error) {
	if s.done || s.waiting || len(s.runs) != len(s.check.ordered) {
		return task.FetchOutcome{}, invalidSession
	}
	out, e := s.q.completeFetchCheck(ctx, s.check, s.runs, s.failures, s.warnings)
	if e == nil {
		s.done = true
	}
	return out, e
}
