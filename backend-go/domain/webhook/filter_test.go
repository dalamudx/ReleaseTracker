package webhook

import "testing"

func TestFilter(t *testing.T) {
	for _, c := range []struct {
		pattern, value string
		yes            bool
	}{{"release/*", "release/a/b", true}, {"stable/[!0-9]", "stable/2", false}, {"[-a]", "-", true}, {"a[", "a[", true}, {"[a-z]", "A", false}, {"?", "文", true}, {`a\*`, `a\x`, true}, {"*foo*x", "foofoo", false}} {
		if glob(c.pattern, c.value) != c.yes {
			t.Fatal(c)
		}
	}
	cfg := Config{Workflow: true, Branches: []string{"main"}}
	if cfg.Reason(Event{Kind: "workflow"}) != "branches_unavailable" || cfg.Reason(Event{Kind: "workflow", Branch: "tag"}) != "branches_mismatch" {
		t.Fatal("branch filter")
	}
}
