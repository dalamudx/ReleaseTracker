package controller

import (
	"github.com/dalamudx/ReleaseTracker/backend/domain/tasklist"
	"github.com/gin-gonic/gin"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Starlette uses the last occurrence of a repeated scalar query parameter.
var groupedDecimal = regexp.MustCompile(`^[+-]?[0-9]+(_[0-9]+)+$`)

func TaskList(reader tasklist.Reader) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Content-Type", "application/json")
		f := tasklist.Filter{Limit: 50}
		q := c.Request.URL.Query()
		var issues []gin.H
		value := func(name string) *string {
			v := q[name]
			if len(v) == 0 {
				return nil
			}
			return &v[len(v)-1]
		}
		issue := func(k, v, typ, msg string, ctx gin.H) {
			e := gin.H{"loc": []string{"query", k}, "type": typ, "msg": msg, "input": v}
			if ctx != nil {
				e["ctx"] = ctx
			}
			issues = append(issues, e)
		}
		integer := func(k string, min, max *int64) *int64 {
			v := value(k)
			if v == nil {
				return nil
			}
			s := strings.TrimSpace(*v)
			if a, b, ok := strings.Cut(s, "."); ok && b != "" && strings.Trim(b, "0") == "" {
				s = a
			}
			if groupedDecimal.MatchString(s) {
				s = strings.ReplaceAll(s, "_", "")
			}
			n, err := strconv.ParseInt(s, 10, 64)
			if err != nil {
				issue(k, *v, "int_parsing", "Input should be a valid integer, unable to parse string as an integer", nil)
				return nil
			}
			if min != nil && n < *min {
				issue(k, *v, "greater_than_equal", "Input should be greater than or equal to "+strconv.FormatInt(*min, 10), gin.H{"ge": *min})
			}
			if max != nil && n > *max {
				issue(k, *v, "less_than_equal", "Input should be less than or equal to "+strconv.FormatInt(*max, 10), gin.H{"le": *max})
			}
			return &n
		}
		literal := func(k string, allowed []string) *string {
			v := value(k)
			if v != nil && !slices.Contains(allowed, *v) {
				expected := "'" + strings.Join(allowed[:len(allowed)-1], "', '") + "' or '" + allowed[len(allowed)-1] + "'"
				issue(k, *v, "literal_error", "Input should be "+expected, gin.H{"expected": expected})
			}
			return v
		}
		zero, one, hundred := int64(0), int64(1), int64(100)
		if n := integer("limit", &one, &hundred); n != nil {
			f.Limit = *n
		}
		f.Before = integer("before", nil, nil)
		f.State = value("state")
		f.Category = literal("category", []string{"processing", "completed", "failed", "approval", "unresolved", "attention", "running"})
		f.Kind = literal("kind", []string{"fetch", "deploy", "recover"})
		if n := integer("offset", &zero, nil); n != nil {
			f.Offset = *n
		}
		if v := value("search"); v != nil {
			f.Search = *v
			if utf8.RuneCountInString(*v) > 200 {
				issue("search", *v, "string_too_long", "String should have at most 200 characters", gin.H{"max_length": 200})
			}
		}
		if v := value("include_total"); v != nil {
			switch strings.ToLower(*v) {
			case "1", "on", "t", "true", "y", "yes":
				f.IncludeTotal = true
			case "0", "off", "f", "false", "n", "no":
			default:
				issue("include_total", *v, "bool_parsing", "Input should be a valid boolean, unable to interpret input", nil)
			}
		}
		if len(issues) > 0 {
			c.JSON(422, gin.H{"detail": issues})
			return
		}
		if reader == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"detail": "Storage service is not initialized"})
			return
		}
		items, total, err := reader.ListTasks(c.Request.Context(), f)
		if err != nil {
			c.JSON(500, gin.H{"detail": "Task list unavailable"})
			return
		}
		if f.IncludeTotal {
			c.Header("X-Total-Count", strconv.Itoa(total))
		}
		c.JSON(200, items)
	}
}
