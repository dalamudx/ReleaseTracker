package runtimeprobe

import (
	"encoding/json"
	"testing"
)

func TestStackRecoverySnapshotPayload(t *testing.T) {
	p := StackReview{ref: StackRef{1, 2, "fixture"}, original: "# original\n", env: []any{map[string]any{"name": "OPTION", "value": "测试\n"}}}
	inv := StackEvidence{Schema: 1, Engine: "fixture", Services: map[string]StackServiceEvidence{"a": {Image: "nginx:1"}, "b": {Image: "nginx:1"}}}
	for _, tc := range []struct {
		image string
		want  any
	}{{"nginx:1", "nginx:1"}, {"nginx:2", nil}} {
		inv.Services["b"] = StackServiceEvidence{Image: tc.image}
		b, e := p.snapshotBytes(inv)
		var s map[string]any
		if e != nil || json.Unmarshal(b, &s) != nil || s["image_at_capture"] != tc.want || s["stack_file"] != p.original {
			t.Fatal("snapshot image or original file differs", e)
		}
	}
	p.env = []any{map[string]any{"name": "OPTION"}}
	if b, e := p.snapshotBytes(inv); e != ErrStack || b != nil {
		t.Fatal("incomplete environment accepted")
	}
}
