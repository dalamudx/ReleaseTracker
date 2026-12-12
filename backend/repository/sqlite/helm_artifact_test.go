package sqlite

import (
	"strings"
	"testing"
)

func TestHelmVersionOnlyReceipt(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	for _, c := range []struct {
		name                      string
		index, submitted, receipt any
		want                      bool
	}{
		{"index_bound", digest, nil, digest, true},
		{"download_bound", nil, digest, digest, true},
		{"empty_index", "", digest, digest, true},
		{"unbound", nil, nil, digest, false},
		{"invalid_index", "bad", digest, digest, false},
		{"wrong_index_type", 17, digest, digest, false},
		{"invalid_download", nil, "bad", digest, false},
		{"download_conflict", digest, "sha256:" + strings.Repeat("b", 64), digest, false},
		{"wrong_receipt", nil, digest, "sha256:" + strings.Repeat("b", 64), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			payload := fields{"targets": []any{fields{"chart_version": "1.1.0", "chart_digest": c.index}}}
			baseline := fields{"kind": "helm_release", "release": fields{"version": 1}}
			if c.submitted != nil {
				baseline["submitted_chart_digest"] = c.submitted
			}
			target := fields{"kind": "helm_release", "release": fields{"version": 2}, "revision_uid": "fixture-uid", "chart_version": "1.1.0", "chart_digest": c.receipt}
			if e := validateHelmReceipt(payload, baseline, target); (e == nil) != c.want {
				t.Fatalf("receipt result: %v; want accepted=%v", e, c.want)
			}
		})
	}
}
