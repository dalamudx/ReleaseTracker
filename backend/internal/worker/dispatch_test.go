package worker

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/schedule"
	"github.com/dalamudx/ReleaseTracker/backend/domain/task"
)

type fakeStore struct {
	policy                 atomic.Pointer[schedule.Policy]
	claims                 atomic.Int64
	startups, ticks, beats atomic.Int64
	lose, stall            bool
	wake                   chan struct{}
}

func (s *fakeStore) WorkerPolicy(context.Context) (schedule.Policy, error) {
	return *s.policy.Load(), nil
}
func (s *fakeStore) RecoverExpired(_ context.Context, start bool) (int64, error) {
	if start {
		s.startups.Add(1)
	} else {
		s.ticks.Add(1)
	}
	return 0, nil
}
func (s *fakeStore) Wakeups() <-chan struct{} { return s.wake }
func (s *fakeStore) Claim(_ context.Context, k string, _ time.Duration, cap int) (*task.Claim, error) {
	if cap != s.policy.Load().Mutations {
		return nil, errors.New("stale capacity")
	}
	s.claims.Add(1)
	return &task.Claim{ID: int64(s.claims.Load()), Kind: k}, nil
}
func (s *fakeStore) Heartbeat(ctx context.Context, _ task.Claim, _ time.Duration) (bool, error) {
	s.beats.Add(1)
	if s.stall {
		<-ctx.Done()
		return false, ctx.Err()
	}
	return !s.lose, nil
}
func TestWakeBeforePoll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &fakeStore{wake: make(chan struct{}, 1)}
		p := schedule.Settings("5", "1", "")
		s.policy.Store(&p)
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		s.wake <- struct{}{}
		go func() {
			if err := Run(ctx, s, map[string]Handler{"deploy": func(context.Context, task.Claim) error { return nil }}); err != nil {
				t.Error(err)
			}
		}()
		synctest.Wait()
		if s.claims.Load() != 1 {
			t.Fatal("wake did not dispatch before poll")
		}
	})
}

func TestDrainAndDynamicPoll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &fakeStore{}
		p := schedule.Settings("2", "2", "")
		s.policy.Store(&p)
		ctx, stop := context.WithCancel(t.Context())
		release := make(chan struct{})
		done := make(chan error, 1)
		worker := func(ctx context.Context, c task.Claim) error {
			select {
			case <-ctx.Done():
				return errors.New("unexpected drain cancellation")
			case <-release:
				return nil
			}
		}
		go func() { done <- Run(ctx, s, map[string]Handler{"fetch": worker, "deploy": worker}) }()
		synctest.Wait()
		if s.startups.Load() != 1 || s.claims.Load() != 0 {
			t.Fatal("startup gate")
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if s.claims.Load() != 5 {
			t.Fatal(s.claims.Load())
		}
		next := schedule.Settings("5", "1", "")
		s.policy.Store(&next)
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if s.ticks.Load() != 2 || s.claims.Load() != 5 {
			t.Fatal(s.ticks.Load(), s.claims.Load())
		}
		time.Sleep(4 * time.Second)
		synctest.Wait()
		if s.ticks.Load() != 2 {
			t.Fatal("old period retained")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if s.ticks.Load() != 3 {
			t.Fatal(s.ticks.Load())
		}
		stop()
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("did not drain")
		default:
		}
		time.Sleep(15 * time.Second)
		synctest.Wait()
		if s.ticks.Load() != 3 || s.claims.Load() != 5 {
			t.Fatal("new work admitted during drain")
		}
		close(release)
		if e := <-done; e != nil {
			t.Fatal(e)
		}
	})
}
func TestHeartbeatLossOrDeadline(t *testing.T) {
	for _, stall := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			s := &fakeStore{lose: true, stall: stall}
			exited := make(chan struct{})
			go func() {
				runClaim(t.Context(), s, task.Claim{}, func(ctx context.Context, _ task.Claim) error { <-ctx.Done(); return ctx.Err() })
				close(exited)
			}()
			synctest.Wait()
			time.Sleep(15 * time.Second)
			synctest.Wait()
			if stall {
				select {
				case <-exited:
					t.Fatal("deadline fired early")
				default:
				}
				time.Sleep(15 * time.Second)
			}
			<-exited
			if s.beats.Load() != 1 {
				t.Fatal(s.beats.Load())
			}
		})
	}
}
