package controller

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestRollbackBody(t *testing.T) {
	for _, c := range []struct {
		label, body string
		status      int
		id          *int64
		include     bool
		issue       string
	}{
		{label: "empty", status: 200},
		{label: "null", body: `null`, status: 200},
		{label: "latest", body: `{"snapshot_id":null,"include_diff":true}`, status: 200, include: true},
		{label: "numeric", body: `{"snapshot_id":1,"include_diff":true}`, status: 200, id: rollbackTestID(1), include: true},
		{label: "string", body: `{"snapshot_id":" 2 ","include_diff":"YES"}`, status: 200, id: rollbackTestID(2), include: true},
		{label: "integral-float", body: `{"snapshot_id":1.0,"include_diff":0}`, status: 200, id: rollbackTestID(1)},
		{label: "bool-id", body: `{"snapshot_id":true,"include_diff":1.0}`, status: 200, id: rollbackTestID(1), include: true},
		{label: "negative", body: `{"snapshot_id":-1}`, status: 200, id: rollbackTestID(-1)},
		{label: "extra", body: `{"other":"ignored","include_diff":"off"}`, status: 200},
		{label: "fraction", body: `{"snapshot_id":1.5}`, status: 422, issue: "int_from_float"},
		{label: "bad-id", body: `{"snapshot_id":"x"}`, status: 422, issue: "int_parsing"},
		{label: "object-id", body: `{"snapshot_id":{}}`, status: 422, issue: "int_type"},
		{label: "null-bool", body: `{"include_diff":null}`, status: 422, issue: "bool_type"},
		{label: "string-bool", body: `{"include_diff":"x"}`, status: 422, issue: "bool_parsing"},
		{label: "numeric-bool", body: `{"include_diff":2}`, status: 422, issue: "bool_parsing"},
		{label: "bad-fingerprint", body: `{"review_fingerprint":true}`, status: 422, issue: "string_type"},
		{label: "array", body: `[]`, status: 422, issue: "model_attributes_type"},
		{label: "malformed", body: `{`, status: 422},
		{label: "multiple", body: `{} {}`, status: 422},
		{label: "oversized", body: `{"other":"` + strings.Repeat("a", 8192) + `"}`, status: 413},
	} {
		t.Run(c.label, func(t *testing.T) {
			w := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(w)
			ctx.Request = httptest.NewRequest("POST", "/", strings.NewReader(c.body))
			value, issues := rollbackBody(ctx)
			status := w.Code
			if len(issues) > 0 {
				status = 422
			}
			if status != c.status {
				t.Fatal(status, w.Body.String(), issues)
			}
			if c.issue != "" && (len(issues) != 1 || issues[0]["type"] != c.issue) {
				t.Fatal(issues)
			}
			if c.status == 200 && (value.Include != c.include || (value.ID == nil) != (c.id == nil) || value.ID != nil && *value.ID != *c.id) {
				t.Fatal(value)
			}
		})
	}
}

func rollbackTestID(n int64) *int64 { return &n }
