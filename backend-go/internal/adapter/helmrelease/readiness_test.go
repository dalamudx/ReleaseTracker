package helmrelease

import "testing"

func TestRevisionReadiness(t *testing.T) {
	for _, tc := range []struct {
		revision int
		status   string
		uid      string
		want     string
	}{
		{2, "deployed", "current", "healthy"},
		{2, "pending-upgrade", "current", "pending"},
		{1, "deployed", "previous", "pending"},
		{2, "failed", "current", "unhealthy"},
		{2, "deployed", "reinstalled", "superseded"},
		{3, "deployed", "newer", "superseded"},
	} {
		live := facts{Revision: tc.revision, Version: "1.0.1", Status: tc.status, RecordUID: tc.uid}
		if got := revisionReadiness(live, 2, "1.0.1", "current")["outcome"]; got != tc.want {
			t.Errorf("%+v: got %v", tc, got)
		}
	}
}
