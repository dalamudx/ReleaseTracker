package runtimeprobe

import (
	"encoding/json"
	"testing"
)

func TestSavedStackScope(t *testing.T) {
	const file = "services: {api: {image: 'nginx:1'}, worker: {image: 'nginx:2'}}"
	current := StackReview{ref: StackRef{4, 7, "fixture"}, original: file}
	spec, err := stackServiceSpec(file)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := current.snapshotBytes(StackEvidence{1, "fixture", spec})
	if err != nil {
		t.Fatal(err)
	}
	both := []string{"api", "worker"}
	if saved, _, err := current.savedStack(wire, both); err != nil || saved.original != file {
		t.Fatal("complete binding rejected", err)
	}
	for _, test := range []struct {
		name    string
		bound   []string
		current string
		edit    func(map[string]any)
	}{
		{"partial", both[:1], file, nil},
		{"duplicate", []string{"api", "api"}, file, nil},
		{"live-renamed", both, "services: {api: {image: 'a:1'}, renamed: {image: 'b:2'}}", nil},
		{"saved-renamed", both, file, func(m map[string]any) { m["stack_file"] = "services: {api: {image: 'a:1'}, renamed: {image: 'b:2'}}" }},
		{"extra-document", both, file, func(m map[string]any) { m["stack_file"] = file + "\n---\nservices: {other: {image: 'a:1'}}" }},
		{"wrong-endpoint", both, file, func(m map[string]any) { m["endpoint_id"] = 42 }},
		{"missing-env", both, file, func(m map[string]any) { delete(m, "env") }},
		{"missing-healthcheck", both, file, func(m map[string]any) {
			delete(obj(obj(obj(m["recovery_evidence"])["services"])["api"]), "healthcheck")
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			m, err := stackJSON(wire)
			if err != nil {
				t.Fatal(err)
			}
			if test.edit != nil {
				test.edit(m)
			}
			b, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			live := current
			live.original = test.current
			if _, _, err = live.savedStack(b, test.bound); err == nil {
				t.Fatal("accepted invalid snapshot or changed scope")
			}
		})
	}
}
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
