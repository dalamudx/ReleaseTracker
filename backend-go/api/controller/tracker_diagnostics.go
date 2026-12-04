package controller

import (
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/channelrule"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/trackermgmt"
	"github.com/gin-gonic/gin"
	"strconv"
	"unicode/utf8"
)

func TrackerDiagnostics(reader trackermgmt.Reader) gin.HandlerFunc {
	return func(c *gin.Context) {
		q := c.Request.URL.Query()
		var issues []gin.H
		required := func(k string) {
			issues = append(issues, gin.H{"type": "missing", "loc": []string{"query", k}, "msg": "Field required", "input": nil})
		}
		bound := func(k string, def int, min int, max int) int {
			before := len(issues)
			v := trackerInt(q, k, def, &issues)
			raw := lastQuery(q, k)
			if raw != nil && len(issues) == before {
				if v < min || max > 0 && v > max {
					t, m, field, n := "greater_than_equal", "Input should be greater than or equal to ", "ge", min
					if k == "tracker_source_id" {
						t, m, field, n = "greater_than", "Input should be greater than ", "gt", 0
					}
					if max > 0 && v > max {
						t, m, field, n = "less_than_equal", "Input should be less than or equal to ", "le", max
					}
					issues = append(issues, gin.H{"type": t, "loc": []string{"query", k}, "msg": m + strconv.Itoa(n), "input": *raw, "ctx": gin.H{field: n}})
				}
			}
			return v
		}
		if !q.Has("tracker_source_id") {
			required("tracker_source_id")
		}
		id := bound("tracker_source_id", 0, 1, 0)
		strParam := func(k string, min, max int) string {
			raw := lastQuery(q, k)
			if raw == nil {
				if min > 0 {
					required(k)
				}
				return ""
			}
			n := utf8.RuneCountInString(*raw)
			if n < min || n > max {
				t, m, key, v := "string_too_short", "at least ", "min_length", min
				if n > max {
					t, m, key, v = "string_too_long", "at most ", "max_length", max
				}
				issues = append(issues, gin.H{"type": t, "loc": []string{"query", k}, "msg": "String should have " + m + strconv.Itoa(v) + " character" + map[bool]string{true: "s"}[v != 1], "input": *raw, "ctx": gin.H{key: v}})
			}
			return *raw
		}
		key := strParam("channel_key", 1, 256)
		offset, limit := bound("offset", 0, 0, 0), bound("limit", 20, 1, 100)
		search := strParam("search", 0, 200)
		if len(issues) > 0 {
			c.JSON(422, gin.H{"detail": issues})
			return
		}
		if reader == nil {
			c.JSON(503, gin.H{"detail": "Storage service is not initialized"})
			return
		}
		result, e := reader.TrackerDiagnostics(c.Request.Context(), c.Param("tracker_name"), int64(id), key, offset, limit, search)
		var rule *channelrule.Error
		switch {
		case errors.Is(e, trackermgmt.ErrSourceNotFound), errors.Is(e, trackermgmt.ErrChannelNotFound):
			c.JSON(404, gin.H{"detail": e.Error()})
		case errors.As(e, &rule):
			c.JSON(422, gin.H{"detail": rule.Error()})
		default:
			trackerResult(c, result, e)
		}
	}
}
