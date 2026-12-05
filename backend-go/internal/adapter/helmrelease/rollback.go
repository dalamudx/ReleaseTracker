package helmrelease

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
	"io"
	"reflect"
	"strconv"
)

// Rollback rechecks the archived values and manifest of the exact native revision. Never substitute an install, a chart with the same name, or the newest revision.
func (r *Release) Rollback(ctx context.Context, before, saved Snapshot, checkpoint Checkpoint) (Snapshot, error) {
	if saved.Target != r.target || before.Target != r.target || checkpoint == nil || saved.Facts.Revision <= 0 || saved.Facts.Revision >= before.Facts.Revision || before.Facts.Status != "deployed" {
		return Snapshot{}, errIdentity
	}
	if saved.Facts.RecordUID != "" {
		k, e := runtimeprobe.NewKubernetes(r.m)
		if e != nil {
			return Snapshot{}, errChanged
		}
		defer k.Close()
		uid, e := k.HelmRecordUID(ctx, r.target.Namespace, r.target.Name, saved.Facts.Revision)
		if e != nil || uid != saved.Facts.RecordUID {
			return Snapshot{}, errChanged
		}
	}
	rev := strconv.Itoa(saved.Facts.Revision)
	b, e := r.command(ctx, "get", "metadata", r.target.Name, "--revision", rev, "-o", "json")
	var m struct {
		Chart, Version string
		Revision       int
	}
	if e != nil || json.Unmarshal(b, &m) != nil || m.Revision != saved.Facts.Revision || m.Chart != saved.Facts.Chart || m.Version != saved.Facts.Version {
		return Snapshot{}, errChanged
	}
	b, e = r.command(ctx, "get", "values", r.target.Name, "--revision", rev, "-o", "json")
	var values map[string]any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if e != nil || d.Decode(&values) != nil || d.Decode(new(any)) != io.EOF {
		return Snapshot{}, errChanged
	}
	if values == nil {
		values = map[string]any{}
	}
	b, e = r.command(ctx, "get", "manifest", r.target.Name, "--revision", rev)
	if e != nil || string(b) != saved.Manifest || !reflect.DeepEqual(values, saved.Values) {
		return Snapshot{}, errChanged
	}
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
	if e != nil || out.Facts.Revision != before.Facts.Revision+1 || out.Facts.Status != "deployed" || out.Facts.Version != saved.Facts.Version || out.Manifest != saved.Manifest || !reflect.DeepEqual(out.Values, saved.Values) {
		return Snapshot{}, errUnknown
	}
	return out, nil
}
