package helmrelease

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
	"io"
	"reflect"
	"strconv"
)

func (r *Release) verifyRevision(ctx context.Context, before, saved Snapshot) error {
	if saved.Target != r.target || before.Target != r.target || saved.Facts.RecordUID == "" || saved.Facts.Revision <= 0 || saved.Facts.Revision >= before.Facts.Revision || before.Facts.Status != "deployed" {
		return errIdentity
	}
	k, e := runtimeprobe.NewKubernetes(r.m)
	if e != nil {
		return errChanged
	}
	defer k.Close()
	uid, e := k.HelmRecordUID(ctx, r.target.Namespace, r.target.Name, saved.Facts.Revision)
	if e != nil || uid != saved.Facts.RecordUID {
		return errChanged
	}
	rev := strconv.Itoa(saved.Facts.Revision)
	b, e := r.command(ctx, "get", "metadata", r.target.Name, "--revision", rev, "-o", "json")
	var m struct {
		Chart, Version string
		Revision       int
	}
	if e != nil || json.Unmarshal(b, &m) != nil || m.Revision != saved.Facts.Revision || m.Chart != saved.Facts.Chart || m.Version != saved.Facts.Version {
		return errChanged
	}
	b, e = r.command(ctx, "get", "values", r.target.Name, "--revision", rev, "-o", "json")
	var values map[string]any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if e != nil || d.Decode(&values) != nil || d.Decode(new(any)) != io.EOF {
		return errChanged
	}
	if values == nil {
		values = map[string]any{}
	}
	b, e = r.command(ctx, "get", "manifest", r.target.Name, "--revision", rev)
	if e != nil || string(b) != saved.Manifest || !reflect.DeepEqual(values, saved.Values) {
		return errChanged
	}
	return nil
}

// Rollback rechecks the exact native revision, including its private values and manifest.
func (r *Release) Rollback(ctx context.Context, before, saved Snapshot, checkpoint Checkpoint) (Snapshot, error) {
	if checkpoint == nil {
		return Snapshot{}, errIdentity
	}
	if err := r.verifyRevision(ctx, before, saved); err != nil {
		return Snapshot{}, err
	}
	rev := strconv.Itoa(saved.Facts.Revision)
	live, e := r.Snapshot(ctx)
	if e != nil || !reflect.DeepEqual(live, before) {
		return Snapshot{}, errChanged
	}
	if e = checkpoint(ctx, live); e != nil {
		return Snapshot{}, e
	}
	if _, e = r.command(ctx, "rollback", r.target.Name, rev); e != nil {
		return Snapshot{}, errUnknown
	}
	out, e := r.Snapshot(ctx)
	if e != nil || out.Facts.RecordUID == "" || out.Facts.Revision != before.Facts.Revision+1 || out.Facts.Status != "deployed" || out.Facts.Version != saved.Facts.Version || out.Manifest != saved.Manifest || !reflect.DeepEqual(out.Values, saved.Values) {
		return Snapshot{}, errUnknown
	}
	return out, nil
}
