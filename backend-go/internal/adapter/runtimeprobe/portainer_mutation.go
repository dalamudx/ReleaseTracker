package runtimeprobe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"time"
)

var errConverging = errors.New("native_stack_converging")

var ErrUnselectedStackPull = errors.New("stack_pull_could_update_unselected_service")

// A Stack PUT can recreate even a digest-pinned peer. This operation is never a service-scoped write.
func (s StackReview) requireWholeStack() error {
	services, e := stackServiceSpec(s.original)
	if e != nil {
		return e
	}
	if s.selected != len(services) {
		return ErrUnselectedStackPull
	}
	return nil
}

// SubmitImages performs one reviewed standalone Stack PUT. HTTP success is submission only.
func (s StackReview) SubmitImages(ctx context.Context, before StackEvidence, checkpoint func(context.Context) error) error {
	if s.client == nil || checkpoint == nil {
		return ErrStack
	}
	if len(s.changed) == 0 {
		return nil
	}
	if e := s.requireWholeStack(); e != nil {
		return e
	}
	return s.put(ctx, s.original, s.patched, s.env, s.env, before, true, checkpoint)
}

// RestoreSnapshot uses the selected snapshot bytes, not an update plan retained in memory.
func (current StackReview) RestoreSnapshot(ctx context.Context, wire json.RawMessage, bound []string, before StackEvidence, checkpoint func(context.Context) error) error {
	if current.client == nil || checkpoint == nil {
		return ErrStack
	}
	saved, evidence, err := current.savedStack(wire, bound)
	if err != nil {
		return err
	}
	return current.restoreSaved(ctx, saved, before, evidence, checkpoint)
}

func (current StackReview) restoreSaved(ctx context.Context, saved StackReview, before, evidence StackEvidence, checkpoint func(context.Context) error) error {
	if before.Engine != evidence.Engine {
		return ErrWorkloadChanged
	}
	return current.put(ctx, current.original, saved.original, current.env, saved.env, before, false, func(ctx context.Context) error {
		if err := saved.VerifyLocalImages(ctx, evidence); err != nil {
			return err
		}
		return checkpoint(ctx)
	})
}
func (s StackReview) put(ctx context.Context, beforeFile, dst string, beforeEnv, env []any, before StackEvidence, pull bool, checkpoint func(context.Context) error) error {
	current, e := s.client.ReviewStackImages(ctx, s.ref, nil)
	if e != nil {
		return e
	}
	if beforeFile != current.original || !reflect.DeepEqual(beforeEnv, current.env) {
		return ErrWorkloadChanged
	}
	actual, e := current.CaptureNative(ctx)
	if e != nil {
		return e
	}
	if !reflect.DeepEqual(actual, before) {
		return ErrWorkloadChanged
	}
	if env == nil {
		env = []any{}
	}
	// Older servers read pullImage; CE 2.45.x accepts either field and ORs them.
	b, e := json.Marshal(map[string]any{"stackFileContent": dst, "env": env, "prune": true, "repullImageAndRedeploy": pull, "pullImage": pull})
	if e != nil {
		return ErrStack
	}
	call, cancel := context.WithTimeout(ctx, s.client.writeTimeout)
	defer cancel()
	req, e := http.NewRequestWithContext(call, "PUT", fmt.Sprintf("%s/stacks/%d?endpointId=%d", strings.TrimSuffix(s.client.target, "/endpoints"), s.ref.ID, s.ref.Endpoint), bytes.NewReader(b))
	if e != nil {
		return ErrStack
	}
	req.Header.Set("X-API-Key", s.client.key)
	req.Header.Set("Content-Type", "application/json")
	if e = checkpoint(call); e != nil {
		return e
	}
	res, e := s.client.client.Do(req)
	if e != nil {
		return ErrSubmissionUnknown
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return ErrSubmissionUnknown
	}
	return nil
}

// WaitNative requires two identical ready observations. Only a confirmed 404 on an individual listed-container inspect is transient, not a 404 for the collection or engine.
// WaitRestored additionally requires the saved Compose document and environment to match, not merely its images.
func (s StackReview) WaitRestored(ctx context.Context, want StackEvidence) error {
	return s.waitNative(ctx, want, s.original, s.env)
}
func (s StackReview) WaitNative(ctx context.Context, want StackEvidence) error {
	return s.waitNative(ctx, want, s.patched, s.env)
}
func (s StackReview) waitNative(ctx context.Context, want StackEvidence, desired string, env []any) error {
	if s.client == nil || want.Schema != 1 || want.Engine == "" || len(want.Services) == 0 {
		return ErrStack
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	var previous map[string]string
	for {
		current, e := s.client.ReviewStackImages(ctx, s.ref, nil)
		if e != nil {
			return e
		}
		state := map[string]string{}
		actual, e := current.captureNative(ctx, state, nil)
		if e != nil && e != errConverging {
			return e
		}
		if e == nil && actual.Engine != want.Engine {
			return ErrWorkloadChanged
		}
		if e == nil && current.original == desired && reflect.DeepEqual(current.env, env) && reflect.DeepEqual(actual, want) {
			if reflect.DeepEqual(previous, state) {
				return nil
			}
			previous = state
		} else {
			previous = nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
