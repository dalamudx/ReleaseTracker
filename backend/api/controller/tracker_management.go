package controller

import (
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/currentview"
	"github.com/dalamudx/ReleaseTracker/backend/domain/trackermgmt"
	"github.com/gin-gonic/gin"
	"net/url"
	"strconv"
	"strings"
)

func trackerInt(q url.Values, k string, def int, issues *[]gin.H) int {
	raw := lastQuery(q, k)
	if raw == nil {
		return def
	}
	s := strings.TrimSpace(*raw)
	if a, b, ok := strings.Cut(s, "."); ok && b != "" && strings.Trim(b, "0") == "" {
		s = a
	}
	if groupedDecimal.MatchString(s) {
		s = strings.ReplaceAll(s, "_", "")
	}
	n, e := strconv.Atoi(s)
	if e != nil {
		*issues = append(*issues, gin.H{"loc": []string{"query", k}, "input": *raw, "type": "int_parsing", "msg": "Input should be a valid integer, unable to parse string as an integer"})
		return def
	}
	return n
}
func trackerResult(c *gin.Context, result map[string]any, e error) {
	switch {
	case errors.Is(e, currentview.ErrTrackerNotFound):
		c.JSON(404, gin.H{"detail": "Tracker not found"})
	case e != nil:
		c.JSON(500, gin.H{"detail": "Tracker query failed"})
	default:
		c.JSON(200, result)
	}
}

func historyPrerelease(q url.Values, issues *[]gin.H) *bool {
	raw := lastQuery(q, "prerelease")
	if raw == nil {
		return nil
	}
	b := false
	switch strings.ToLower(*raw) {
	case "1", "true", "on", "y", "yes", "t":
		b = true
	case "0", "false", "off", "n", "no", "f":
	default:
		*issues = append(*issues, gin.H{"loc": []string{"query", "prerelease"}, "input": *raw, "type": "bool_parsing", "msg": "Input should be a valid boolean, unable to interpret input"})
	}
	return &b
}

func trackerRead(reader trackermgmt.Reader, history bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		name := c.Param("tracker_name")
		q := c.Request.URL.Query()
		var issues []gin.H
		skip, limit := 0, 20
		if name == "" || history {
			skip = trackerInt(q, "skip", 0, &issues)
			limit = trackerInt(q, "limit", 20, &issues)
		}
		var pre *bool
		if history {
			pre = historyPrerelease(q, &issues)
		}
		if len(issues) > 0 {
			c.JSON(422, gin.H{"detail": issues})
			return
		}
		if reader == nil {
			c.JSON(503, gin.H{"detail": "Storage service is not initialized"})
			return
		}
		var search string
		if v := lastQuery(q, "search"); v != nil {
			search = *v
		}
		var result map[string]any
		var e error
		switch {
		case history:
			result, e = reader.TrackerHistory(c.Request.Context(), name, skip, limit, search, pre)
		case name != "":
			result, e = reader.TrackerDetail(c.Request.Context(), name)
		default:
			result, e = reader.TrackerPage(c.Request.Context(), skip, limit, search, q.Get("failed") == "true")
		}
		trackerResult(c, result, e)
	}
}
func TrackerManagement(r trackermgmt.Reader) gin.HandlerFunc { return trackerRead(r, false) }
func TrackerHistory(r trackermgmt.Reader) gin.HandlerFunc    { return trackerRead(r, true) }
