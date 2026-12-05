package recovery

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestCurrentReviewOnly(t *testing.T) {
	secret := "fixture-private-value"
	obj := func(n string) Object {
		return Object{"replicas": json.Number(n), "template": Object{"spec": Object{"containers": []any{Object{"name": "web", "image": "nginx:1", "env": []any{Object{"name": "KEY", "value": secret}}}}}}}
	}
	current := obj("3")
	desired := obj("1")
	sign := func(c, d Object, id int64) Diff {
		x, e := NewComparison("uid", ProjectSpec(c), ProjectSpec(d)).Review([]byte("fixture"), Object{}, Object{}, Object{}, id)
		if e != nil {
			t.Fatal(e)
		}
		return x
	}
	before := sign(current, desired, 1)
	current["replicas"] = json.Number("4")
	fresh := sign(current, desired, 1)
	if before.Fingerprint == nil || fresh.Fingerprint == nil || *before.Fingerprint == *fresh.Fingerprint || *fresh.Fingerprint == *sign(current, desired, 2).Fingerprint {
		t.Fatal("review not bound to current state and chosen snapshot")
	}
	current["extra"] = secret
	diff := sign(current, desired, 1)
	raw, _ := json.Marshal(diff)
	if strings.Contains(string(raw), secret) || !strings.Contains(string(raw), "[REDACTED]") {
		t.Fatal("private difference leaked")
	}
	for i := range 1001 {
		current[fmt.Sprint(i)] = true
	}
	d := sign(current, desired, 1)
	if !d.Truncated || d.Fingerprint != nil {
		t.Fatal("signed truncated diff")
	}
}
func TestListDiff(t *testing.T) {
	var changes []int
	if !listChanges([]any{"a", "b", "c"}, []any{"a", "x", "b", "y"}, func(i int, _ any, _ bool, _ any, _ bool) { changes = append(changes, i) }) || fmt.Sprint(changes) != "[1 3]" {
		t.Fatal(changes)
	}
}
