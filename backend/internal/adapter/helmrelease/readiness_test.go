package helmrelease

import (
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/readiness"
)

func TestIncompleteHelmEvidenceStopsBeforeConnecting(t *testing.T) {
	for _, target := range []readiness.Object{
		{"kind": "helm_release", "release": readiness.Object{"version": 37}, "workloads": readiness.Object{"Deployment/app": readiness.Object{}}},
		{"kind": "helm_release", "release": readiness.Object{"version": 37}, "chart_version": "2"},
		{"kind": "helm_release", "release": readiness.Object{"version": 37}, "revision_uid": "uid"},
	} {
		got, err := DeploymentReadiness(t.Context(), deployenv.Material{}, nil, readiness.Object{"target": target})
		if err != nil || got["outcome"] != "unsupported" || got["message"] != "Helm deployment evidence incomplete" {
			t.Fatal(got, err)
		}
	}
}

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
