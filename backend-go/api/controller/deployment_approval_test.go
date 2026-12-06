package controller

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/taskmgmt"
	"github.com/gin-gonic/gin"
)

type approvalStub struct {
	calls int
	input taskmgmt.PlanApproval
	err   error
}

func (s *approvalStub) ApproveDeploymentPlan(_ context.Context, token string, id int64, in taskmgmt.PlanApproval, _ taskmgmt.PlanEvidenceRead) (taskmgmt.ApprovalReceipt, error) {
	s.calls++
	s.input = in
	if token != "fixture" || id != 100 {
		panic("unexpected request")
	}
	return taskmgmt.ApprovalReceipt{TaskID: id, PlanID: in.PlanID, Status: "queued"}, s.err
}

func TestDeploymentApprovalBody(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		code       int
	}{
		{"valid", `{"plan_id":1,"fingerprint":"review","plan_reviewed":true}`, 202},
		{"numeric", `{"plan_id":1e0,"fingerprint":"review","plan_reviewed":1.0}`, 202},
		{"string", `{"plan_id":"1","fingerprint":"review","plan_reviewed":true}`, 202},
		{"empty", "", 422}, {"null", "null", 422}, {"missing", "{}", 422},
		{"list", "[]", 422}, {"syntax", "{", 422},
		{"trailing", `{"plan_id":1,"fingerprint":"review","plan_reviewed":true} {}`, 422},
		{"fractional", `{"plan_id":1.5,"fingerprint":"review","plan_reviewed":true}`, 422},
		{"review-required", `{"plan_id":1,"fingerprint":"review","plan_reviewed":false}`, 422},
		{"string-review", `{"plan_id":1,"fingerprint":"review","plan_reviewed":"true"}`, 422},
		{"null-fingerprint", `{"plan_id":1,"fingerprint":null,"plan_reviewed":true}`, 422},
		{"large-exponent", `{"plan_id":1e999999999999999999999999999999,"fingerprint":"review","plan_reviewed":true}`, 422},
		{"small-exponent", `{"plan_id":1e-999999999,"fingerprint":"review","plan_reviewed":true}`, 422},
		{"large-body", `{"fingerprint":"` + strings.Repeat("x", 8192) + `"}`, 413},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &approvalStub{}
			r := gin.New()
			RegisterDeploymentApproval(r, s, nil)
			req := httptest.NewRequest("POST", "/api/tasks/100/approve", strings.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer fixture")
			res := httptest.NewRecorder()
			r.ServeHTTP(res, req)
			if res.Code != tc.code {
				t.Fatal(res.Code, res.Body.String())
			}
			if tc.code == 202 {
				if s.calls != 1 || s.input.PlanID != 1 || s.input.Fingerprint != "review" {
					t.Fatal(s)
				}
			} else if s.calls != 0 {
				t.Fatal("invalid input reached store")
			}
		})
	}
}

func TestDeploymentApprovalError(t *testing.T) {
	for _, err := range []error{taskmgmt.ErrApprovalStale, taskmgmt.ErrPlanChanged, taskmgmt.ErrNotAwaitingApproval, taskmgmt.ErrTargetOwned, taskmgmt.ErrManagedChanged, errors.New("private-runtime-token")} {
		t.Run(err.Error(), func(t *testing.T) {
			s := &approvalStub{err: err}
			r := gin.New()
			RegisterDeploymentApproval(r, s, nil)
			req := httptest.NewRequest("POST", "/api/tasks/100/approve", strings.NewReader(`{"plan_id":1,"fingerprint":"review","plan_reviewed":true}`))
			req.Header.Set("Authorization", "Bearer fixture")
			res := httptest.NewRecorder()
			r.ServeHTTP(res, req)
			want := 409
			if err.Error() == "private-runtime-token" {
				want = 500
			}
			if res.Code != want || strings.Contains(res.Body.String(), "private-runtime-token") {
				t.Fatal(res.Code, res.Body.String())
			}
		})
	}
}
