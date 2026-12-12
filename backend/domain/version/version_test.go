package version

import (
	"cmp"
	"encoding/json"
	"os"
	"testing"
)

func TestReleasedComparisonClasses(t *testing.T) {
	raw, err := os.ReadFile("../../../compat/vectors/version_order.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Invalid []string
		Ordered [][]string
	}
	if err = json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	for _, s := range v.Invalid {
		if _, ok := Parse(s); ok {
			t.Errorf("accepted %q", s)
		}
	}
	for i, group := range v.Ordered {
		for _, a := range group {
			x, ok := Parse(a)
			if !ok {
				t.Fatalf("rejected %q", a)
			}
			for j, other := range v.Ordered {
				for _, b := range other {
					y, ok := Parse(b)
					if !ok || x.Compare(y) != cmp.Compare(i, j) {
						t.Fatalf("%q vs %q", a, b)
					}
				}
			}
		}
	}
}
func TestM0Pairs(t *testing.T) {
	b, err := os.ReadFile("../../../compat/vectors/release.json")
	if err != nil {
		t.Fatal(err)
	}
	var oracle struct {
		Versions []struct {
			Left, Right string
			Comparison  *int
		}
	}
	if err = json.Unmarshal(b, &oracle); err != nil {
		t.Fatal(err)
	}
	for _, pair := range oracle.Versions {
		a, ok := Parse(pair.Left)
		z, valid := Parse(pair.Right)
		if ok && valid {
			if pair.Comparison == nil || a.Compare(z) != *pair.Comparison {
				t.Fatal(pair.Left, pair.Right)
			}
		} else if pair.Comparison != nil {
			t.Fatal("unexpectedly invalid")
		}
	}
}
