package readiness

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

func TestReleasedSSHProbe(t *testing.T) {
	path := os.Getenv("RT_SSH_PROBE")
	if path == "" {
		t.Skip("requires released SSH observer fixture")
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	var cases []struct {
		Mode                        string
		Current, Verification, Want Object
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if e = d.Decode(&cases); e != nil || len(cases) < 40 {
		t.Fatal("invalid observer fixture", e)
	}
	for _, c := range cases {
		t.Run(c.Mode, func(t *testing.T) {
			before, _ := json.Marshal(c.Verification)
			got := SSHNativeResult(c.Current, c.Verification)
			after, _ := json.Marshal(c.Verification)
			if !bytes.Equal(before, after) {
				t.Fatal("observer mutated persisted input")
			}
			a, _ := json.Marshal(got)
			b, _ := json.Marshal(c.Want)
			if !bytes.Equal(a, b) {
				t.Fatalf("got %s\nwant %s", a, b)
			}
		})
	}
}

func TestSSHIdentityEnrollmentRequiresDurability(t *testing.T) {
	row := Object{"id": "new", "image_id": "digest", "image": "nginx:2", "state": Object{"Running": true}, "restart_count": 0}
	current := Object{"kind": "ssh_compose", "images": Object{"b": "nginx:2"}, "containers": Object{"b": []any{row}}}
	v := Object{"baseline": Object{"containers": Object{"b": []any{Object{"id": "old"}}}}, "target": Object{}, "readiness_context": Object{"counts": Object{"b": 1}, "targets": Object{"b": "nginx:2"}, "expected": Object{"b": "digest"}}}
	first := SSHNativeResult(current, v)
	if first["outcome"] != "pending" || first["verification_update"] == nil {
		t.Fatal(first)
	}
	if second := SSHNativeResult(current, v); second["outcome"] != "pending" {
		t.Fatal("undurable enrollment reported success")
	}
	v["target"] = object(first["verification_update"])["target"]
	if final := SSHNativeResult(current, v); final["outcome"] != "healthy" {
		t.Fatal(final)
	}
	// Model the database handoff rather than retaining pointers into the probe response.
	persisted, _ := json.Marshal(v)
	if e := json.Unmarshal(persisted, &v); e != nil {
		t.Fatal(e)
	}
	row["restart_count"] = 1
	if got := SSHNativeResult(current, v); got["outcome"] != "unhealthy" {
		t.Fatal("changed input aliased target", got)
	}
}
