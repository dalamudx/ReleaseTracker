package controller

import (
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/taskmgmt"
	"github.com/gin-gonic/gin"
)

func RegisterDeploymentApproval(r gin.IRoutes, store taskmgmt.PlanApprover, read taskmgmt.PlanEvidenceRead) {
	r.POST("/api/tasks/:id/approve", func(c *gin.Context) {
		token, ok := sessionToken(c, true)
		if !ok {
			return
		}
		var issues []gin.H
		id := trackerInt(url.Values{"task_id": []string{c.Param("id")}}, "task_id", 0, &issues)
		for _, issue := range issues {
			issue["loc"] = []string{"path", "task_id"}
		}
		in, bodyIssues := deploymentApprovalBody(c)
		if c.Writer.Written() {
			return
		}
		issues = append(issues, bodyIssues...)
		if len(issues) > 0 {
			c.JSON(422, gin.H{"detail": issues})
			return
		}
		if store == nil {
			c.JSON(503, gin.H{"detail": "Storage service is not initialized"})
			return
		}
		out, e := store.ApproveDeploymentPlan(c.Request.Context(), token, int64(id), in, read)
		if e != nil {
			deploymentPlanError(c, e)
			return
		}
		c.JSON(202, out)
	})
}

func deploymentApprovalBody(c *gin.Context) (out taskmgmt.PlanApproval, issues []gin.H) {
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 8192))
	decoder.UseNumber()
	var body map[string]any
	if e := decoder.Decode(&body); e != nil {
		var large *http.MaxBytesError
		if errors.As(e, &large) {
			c.JSON(413, gin.H{"detail": "Request body too large"})
		} else if e == io.EOF {
			issues = append(issues, gin.H{"type": "missing", "loc": []string{"body"}, "msg": "Field required", "input": nil})
		} else {
			c.JSON(422, gin.H{"detail": "Invalid deployment approval payload"})
		}
		return
	}
	if decoder.Decode(new(any)) != io.EOF {
		c.JSON(422, gin.H{"detail": "Invalid deployment approval payload"})
		return
	}
	if body == nil {
		return out, []gin.H{{"type": "missing", "loc": []string{"body"}, "msg": "Field required", "input": nil}}
	}
	for _, key := range []string{"plan_id", "fingerprint", "plan_reviewed"} {
		v, exists := body[key]
		if !exists {
			issues = append(issues, gin.H{"type": "missing", "loc": []string{"body", key}, "msg": "Field required", "input": body})
			continue
		}
		issue := gin.H{"loc": []string{"body", key}, "input": v}
		switch key {
		case "plan_id":
			kind, msg := "int_type", "Input should be a valid integer"
			valid := false
			switch n := v.(type) {
			case bool:
				valid = true
				if n {
					out.PlanID = 1
				}
			case string:
				var e error
				out.PlanID, e = strconv.ParseInt(strings.TrimSpace(n), 10, 64)
				valid = e == nil
				kind, msg = "int_parsing", "Input should be a valid integer, unable to parse string as an integer"
			case json.Number:
				out.PlanID, valid = approvalInteger(n)
				kind, msg = "int_from_float", "Input should be a valid integer, got a number with a fractional part"
			}
			if valid {
				continue
			}
			issue["type"], issue["msg"] = kind, msg
		case "fingerprint":
			var ok bool
			out.Fingerprint, ok = v.(string)
			if ok {
				continue
			}
			issue["type"], issue["msg"] = "string_type", "Input should be a valid string"
		case "plan_reviewed":
			if v == true {
				continue
			}
			if n, ok := v.(json.Number); ok {
				if value, ok := approvalInteger(n); ok && value == 1 {
					continue
				}
			}
			issue["type"], issue["msg"], issue["ctx"] = "literal_error", "Input should be True", gin.H{"expected": "True"}
		}
		issues = append(issues, issue)
	}
	return
}

func approvalInteger(n json.Number) (int64, bool) {
	text := string(n)
	// Bound exponent work as well as request bytes before constructing an exact rational.
	if i := strings.IndexAny(text, "eE"); i >= 0 {
		exp, e := strconv.Atoi(text[i+1:])
		if e != nil || exp < -8192 || exp > 8192 {
			return 0, strings.Trim(text[:i], "-0.") == ""
		}
	}
	value, ok := new(big.Rat).SetString(text)
	if !ok || !value.IsInt() || !value.Num().IsInt64() {
		return 0, false
	}
	return value.Num().Int64(), true
}
