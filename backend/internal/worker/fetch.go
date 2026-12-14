package worker

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/task"
)

type FetchStore interface {
	PrepareFetch(context.Context, task.Claim) (*task.Completion, error)
	StartAttempt(context.Context, task.Claim) (int, error)
	Finish(context.Context, task.Claim, task.Completion) (bool, error)
}

// Provider failures are classified outcomes; an interrupted or lost attempt must not be settled as success.
type FetchOutcome = task.FetchOutcome

func FetchHandler(store FetchStore, execute func(context.Context, task.Claim) (FetchOutcome, error)) Handler {
	return func(ctx context.Context, c task.Claim) error {
		if c.Kind != "fetch" || execute == nil {
			return errors.New("invalid fetch handler")
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		var end task.Completion
		if c.Attempts > c.MaxRetries {
			code := "retry_budget_exhausted"
			end = task.Completion{State: "failed", Code: &code}
		} else {
			d, e := store.PrepareFetch(ctx, c)
			if e != nil {
				return e
			}
			if d != nil {
				end = *d
			} else {
				n, e := store.StartAttempt(ctx, c)
				if errors.Is(e, task.ErrFetchChanged) {
					code := task.ErrFetchChanged.Error()
					_, e = store.Finish(ctx, c, task.Completion{State: "superseded", Code: &code, Result: c.Result})
					return e
				}
				if e != nil || n == 0 {
					return e
				}
				c.Attempts = n
				result, e := execute(ctx, c)
				if e != nil {
					return e
				}
				end = result.End
				switch end.State {
				case "succeeded", "no_change", "failed", "superseded":
				default:
					return errors.New("invalid fetch outcome")
				}
				if end.State == "failed" && result.Retryable && n <= c.MaxRetries {
					due := time.Now().Add(fetchRetryDelay(n, result.RetryAfter, rand.Float64()))
					end.DueAt = &due
					end.State = "retry_wait"
				}
			}
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		if end.State != "queued" {
			var prior map[string]json.RawMessage
			if len(c.Result) > 0 {
				if e := json.Unmarshal(c.Result, &prior); e != nil {
					return e
				}
			}
			if prior == nil {
				prior = map[string]json.RawMessage{}
			}
			if end.State == "succeeded" || end.State == "no_change" {
				delete(prior, "source_failures")
			}
			if len(end.Result) > 0 {
				if e := json.Unmarshal(end.Result, &prior); e != nil {
					return e
				}
			}
			var e error
			end.Result, e = json.Marshal(prior)
			if e != nil {
				return e
			}
		}
		_, e := store.Finish(ctx, c, end)
		return e
	}
}

func fetchRetryDelay(attempt int, after time.Duration, jitter float64) time.Duration {
	base := [...]time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute}[min(max(attempt-1, 0), 2)]
	return max(after, base+time.Duration(float64(base)*0.1*jitter))
}
