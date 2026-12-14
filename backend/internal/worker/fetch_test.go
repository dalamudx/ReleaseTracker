package worker

import (
	"context"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/task"
	"testing"
	"time"
)

type fetchStub struct {
	startErr                             error
	prep                                 *task.Completion
	attempt, started, prepared, finished int
	end                                  task.Completion
}

func (s *fetchStub) PrepareFetch(context.Context, task.Claim) (*task.Completion, error) {
	s.prepared++
	return s.prep, nil
}
func (s *fetchStub) StartAttempt(context.Context, task.Claim) (int, error) {
	s.started++
	return s.attempt, s.startErr
}
func (s *fetchStub) Finish(_ context.Context, _ task.Claim, end task.Completion) (bool, error) {
	s.finished++
	s.end = end
	return true, nil
}
func TestFetchRevokedBetweenPrepareAndStart(t *testing.T) {
	s := &fetchStub{startErr: task.ErrFetchChanged}
	e := FetchHandler(s, func(context.Context, task.Claim) (FetchOutcome, error) {
		t.Fatal("unauthorized upstream request")
		return FetchOutcome{}, nil
	})(t.Context(), task.Claim{Kind: "fetch"})
	if e != nil || s.started != 1 || s.finished != 1 || s.end.State != "superseded" || s.end.Code == nil || *s.end.Code != "configuration_changed" {
		t.Fatal(s, e)
	}
}
func TestFetchWorker(t *testing.T) {
	c := task.Claim{Kind: "fetch", MaxRetries: 1, Result: []byte(`{"previous":true}`)}
	for _, name := range []string{"cooldown", "superseded", "spent", "lost", "retry", "final", "success", "cancelled"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s := &fetchStub{attempt: 1}
			c := c
			state := "failed"
			switch name {
			case "cooldown":
				s.prep = &task.Completion{State: "queued", Result: c.Result}
			case "superseded":
				s.prep = &task.Completion{State: "superseded"}
			case "spent":
				c.Attempts = 2
			case "lost":
				s.attempt = 0
			case "final":
				s.attempt = 2
			case "success":
				state = "no_change"
				c.Result = []byte(`{"previous":true,"source_failures":[{"code":"upstream_timeout"}]}`)
			}
			called := false
			e := FetchHandler(s, func(_ context.Context, c task.Claim) (FetchOutcome, error) {
				called = true
				if c.Attempts != s.attempt {
					t.Fatal("attempt numbering")
				}
				if name == "cancelled" {
					cancel()
				}
				return FetchOutcome{End: task.Completion{State: state, Result: []byte(`{"new":1}`)}, Retryable: true}, nil
			})(ctx, c)
			if name == "cancelled" {
				if !errors.Is(e, context.Canceled) || s.finished != 0 {
					t.Fatal(e, s.finished)
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			switch name {
			case "lost":
				if s.finished != 0 || called {
					t.Fatal("lost claim settled")
				}
			case "spent", "cooldown", "superseded":
				if s.started != 0 || s.finished != 1 || called {
					t.Fatal("used attempt", s)
				}
			default:
				if !called || s.finished != 1 || string(s.end.Result) != `{"new":1,"previous":true}` {
					t.Fatal(s)
				}
				if (s.end.State == "retry_wait") != (name == "retry") {
					t.Fatal(s.end)
				}
			}
		})
	}
	for i, n := range []int{30, 120, 600, 600} {
		base := time.Duration(n) * time.Second
		if fetchRetryDelay(i+1, 0, 0) != base || fetchRetryDelay(i+1, 0, 1) != base+base/10 || fetchRetryDelay(i+1, time.Hour, 0) != time.Hour {
			t.Fatal(i)
		}
	}
}
