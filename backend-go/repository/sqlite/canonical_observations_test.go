package sqlite

import (
	"testing"
	"time"
)

func TestCanonicalGroupsRequireOneNonFloatingRelease(t *testing.T) {
	members := []canonicalMember{{id: 1, kind: "github", tag: "release/v1", version: "1"}, {id: 2, kind: "gitlab", tag: "v2", version: "2"}, {id: 3, kind: "gitea", tag: "latest", version: "latest"}, {id: 4, kind: "container", tag: "1", commit: "ambiguous"}, {id: 5, kind: "container", tag: "2", commit: "ambiguous"}, {id: 6, kind: "container", tag: "LATEST", commit: "floating"}, {id: 7, kind: "container", tag: "v1", commit: "unique"}, {id: 8, kind: "container", tag: "dev", commit: "unique"}, {id: 9, kind: "helm", tag: "v1", version: "app", commit: "chart"}}
	groups, err := canonicalGroups(members)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"1": 3, "2": 1, "latest": 1, "ambiguous": 2, "floating": 1, "chart": 1}
	if len(groups) != len(want) {
		t.Fatal(groups)
	}
	for key, n := range want {
		if len(groups[key]) != n {
			t.Fatal(key, groups[key])
		}
	}
	if _, e := canonicalGroups([]canonicalMember{{kind: "github", tag: "version/"}}); e == nil {
		t.Fatal("empty key")
	}
}
func TestCanonicalPrimary(t *testing.T) {
	first := canonicalMember{id: 2, kind: "github", rank: 1, published: time.Unix(50, 0)}
	for _, other := range []canonicalMember{{id: 1, kind: "container", rank: 0}, {id: 1, kind: "gitea", rank: 2, published: time.Unix(100, 0)}, {id: 1, kind: "gitlab", rank: 1, published: time.Unix(49, 0)}, {id: 3, kind: "gitlab", rank: 1, published: time.Unix(50, 0)}} {
		if !first.precedes(other) || other.precedes(first) {
			t.Fatal(first, other)
		}
	}
}
