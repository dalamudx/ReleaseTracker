package controller

import (
	"errors"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/currentview"
	"github.com/gin-gonic/gin"
	"net/url"
	"strconv"
	"strings"
)

func lastQuery(q url.Values, name string) *string {
	vs := q[name]
	if len(vs) == 0 {
		return nil
	}
	return &vs[len(vs)-1]
}
func currentResult(c *gin.Context, result any, err error, name string, channel *string) {
	switch {
	case err == nil:
		c.JSON(200, result)
	case errors.Is(err, currentview.ErrTrackerNotFound):
		c.JSON(404, gin.H{"detail": "Not found"})
	case errors.Is(err, currentview.ErrChannelNotFound) && channel != nil:
		c.JSON(400, gin.H{"detail": fmt.Sprintf("Tracker '%s' does not define channel '%s'.", name, *channel)})
	default:
		c.JSON(500, gin.H{"detail": "Current release projection unavailable"})
	}
}
func CurrentView(reader currentview.Reader) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Content-Type", "application/json")
		if reader == nil {
			c.JSON(503, gin.H{"detail": "Storage service is not initialized"})
			return
		}
		name := c.Param("tracker_name")
		ch := lastQuery(c.Request.URL.Query(), "channel")
		r, e := reader.Current(c.Request.Context(), name, ch)
		currentResult(c, r, e, name, ch)
	}
}
func LatestCurrent(reader currentview.Reader) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Content-Type", "application/json")
		q := c.Request.URL.Query()
		f := currentview.Filter{Tracker: lastQuery(q, "tracker"), Channel: lastQuery(q, "channel"), Search: lastQuery(q, "search"), Limit: 5}
		var issues []gin.H
		invalid := func(k, v, t, m string) {
			issues = append(issues, gin.H{"loc": []string{"query", k}, "input": v, "type": t, "msg": m})
		}
		if v := lastQuery(q, "limit"); v != nil {
			s := strings.TrimSpace(*v)
			if a, b, ok := strings.Cut(s, "."); ok && b != "" && strings.Trim(b, "0") == "" {
				s = a
			}
			if groupedDecimal.MatchString(s) {
				s = strings.ReplaceAll(s, "_", "")
			}
			n, e := strconv.ParseInt(s, 10, 64)
			if e != nil && !errors.Is(e, strconv.ErrRange) {
				invalid("limit", *v, "int_parsing", "Input should be a valid integer, unable to parse string as an integer")
			} else {
				f.Limit = int(max(1, min(100, n)))
			}
		}
		if v := lastQuery(q, "prerelease"); v != nil {
			b := false
			switch strings.ToLower(*v) {
			case "1", "t", "true", "on", "y", "yes":
				b = true
			case "0", "f", "false", "off", "n", "no":
			default:
				invalid("prerelease", *v, "bool_parsing", "Input should be a valid boolean, unable to interpret input")
			}
			f.Prerelease = &b
		}
		if len(issues) > 0 {
			c.JSON(422, gin.H{"detail": issues})
			return
		}
		if q.Has("include_history") {
			c.JSON(400, gin.H{"detail": "`include_history` has been removed. `/api/releases` is history-only. Use `/api/trackers/{tracker_name}/releases/history` for tracker history, `/api/trackers/{tracker_name}/current` for current projection, or `/api/releases/latest` for latest current summaries."})
			return
		}
		if f.Channel != nil && f.Tracker == nil {
			c.JSON(400, gin.H{"detail": "`channel` filter requires `tracker` on `/api/releases/latest` because channel definitions are tracker-local."})
			return
		}
		if reader == nil {
			c.JSON(503, gin.H{"detail": "Storage service is not initialized"})
			return
		}
		r, e := reader.Latest(c.Request.Context(), f)
		var name string
		if f.Tracker != nil {
			name = *f.Tracker
		}
		currentResult(c, r, e, name, f.Channel)
	}
}
