package controller

import (
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/currentview"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/trackermgmt"
	"github.com/gin-gonic/gin"
	"net/http"
	"strconv"
	"strings"
)

func TrackerManagement(reader trackermgmt.Reader) gin.HandlerFunc {
	return func(c *gin.Context) {
		name := c.Param("tracker_name")
		skip, limit := 0, 20
		q := c.Request.URL.Query()
		var issues []gin.H
		if name == "" {
			for _, v := range []struct {
				k string
				n *int
			}{{"skip", &skip}, {"limit", &limit}} {
				if raw := lastQuery(q, v.k); raw != nil {
					s := strings.TrimSpace(*raw)
					if a, b, ok := strings.Cut(s, "."); ok && b != "" && strings.Trim(b, "0") == "" {
						s = a
					}
					if groupedDecimal.MatchString(s) {
						s = strings.ReplaceAll(s, "_", "")
					}
					n, e := strconv.Atoi(s)
					if e != nil {
						issues = append(issues, gin.H{"loc": []string{"query", v.k}, "input": *raw, "type": "int_parsing", "msg": "Input should be a valid integer, unable to parse string as an integer"})
					} else {
						*v.n = n
					}
				}
			}
		}
		if len(issues) > 0 {
			c.JSON(422, gin.H{"detail": issues})
			return
		}
		if reader == nil {
			c.JSON(503, gin.H{"detail": "Storage service is not initialized"})
			return
		}
		var result map[string]any
		var e error
		if name != "" {
			result, e = reader.TrackerDetail(c.Request.Context(), name)
		} else {
			var search string
			if v := lastQuery(q, "search"); v != nil {
				search = *v
			}
			result, e = reader.TrackerPage(c.Request.Context(), skip, limit, search)
		}
		switch {
		case errors.Is(e, currentview.ErrTrackerNotFound):
			c.JSON(404, gin.H{"detail": "Tracker not found"})
		case e != nil:
			c.JSON(500, gin.H{"detail": "Tracker query failed"})
		default:
			c.JSON(http.StatusOK, result)
		}
	}
}
