package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/notifications"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/templates"
	"github.com/gin-gonic/gin"
)

type notifierStore interface {
	CountNotifiers(context.Context, string) (int, error)
	ListNotifiersPaginated(context.Context, int, int, string) ([]notifications.Notifier, error)
	GetNotifier(context.Context, int64) (*notifications.Notifier, error)
	CreateNotifier(context.Context, notifications.CreateInput) (notifications.Notifier, error)
	UpdateNotifier(context.Context, int64, notifications.UpdateInput) (notifications.Notifier, error)
	DeleteNotifier(context.Context, int64) error
	GetNotificationTemplate(context.Context, *int64) (templates.Template, error)
	SystemTimezone(context.Context) (string, error)
}

func RegisterNotifiers(r gin.IRoutes, store notifierStore, access identity.Access, deliverer notifications.Deliverer) {
	r.GET("/api/notifiers", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		skip := 0
		if raw := c.Query("skip"); raw != "" {
			v, err := strconv.Atoi(raw)
			if err != nil {
				c.JSON(422, gin.H{"detail": "Invalid skip"})
				return
			}
			skip = v
		}
		limit := 20
		if raw := c.Query("limit"); raw != "" {
			v, err := strconv.Atoi(raw)
			if err != nil {
				c.JSON(422, gin.H{"detail": "Invalid limit"})
				return
			}
			limit = v
		}
		search := c.Query("search")
		total, err := store.CountNotifiers(c.Request.Context(), search)
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		items, err := store.ListNotifiersPaginated(c.Request.Context(), skip, limit, search)
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(200, gin.H{
			"items": items,
			"total": total,
			"skip":  skip,
			"limit": limit,
		})
	})

	r.GET("/api/notifiers/:notifier_id", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("notifier_id"), 10, 64)
		if err != nil {
			c.JSON(422, gin.H{"detail": "Invalid notifier_id"})
			return
		}
		item, err := store.GetNotifier(c.Request.Context(), id)
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		if item == nil {
			c.JSON(404, gin.H{"detail": "Notifier not found"})
			return
		}
		c.JSON(200, item)
	})

	r.POST("/api/notifiers", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		var raw map[string]json.RawMessage
		d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 32768))
		err := d.Decode(&raw)
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			c.JSON(413, gin.H{"detail": "Request body too large"})
			return
		}
		if err != nil || d.Decode(new(any)) != io.EOF || raw == nil {
			c.JSON(422, gin.H{"detail": "Invalid notifier request"})
			return
		}
		in := notifications.CreateInput{
			Events:   []string{"new_release"},
			Enabled:  true,
			Language: "en",
		}
		if v, ok := raw["name"]; ok && string(v) != "null" {
			_ = json.Unmarshal(v, &in.Name)
		}
		if in.Name == "" {
			c.JSON(400, gin.H{"detail": "Name is required"})
			return
		}
		if v, ok := raw["url"]; ok && string(v) != "null" {
			_ = json.Unmarshal(v, &in.URL)
		}
		if in.URL == "" {
			c.JSON(400, gin.H{"detail": "URL is required"})
			return
		}
		rawType := ""
		if v, ok := raw["type"]; ok && string(v) != "null" {
			if json.Unmarshal(v, &rawType) != nil {
				c.JSON(400, gin.H{"detail": "Unsupported notifier type"})
				return
			}
		}
		normType, err := notifications.NormalizeType(rawType)
		if err != nil {
			c.JSON(400, gin.H{"detail": err.Error()})
			return
		}
		in.Type = normType
		if v, ok := raw["events"]; ok && string(v) != "null" {
			var evs []string
			if json.Unmarshal(v, &evs) != nil || evs == nil {
				c.JSON(400, gin.H{"detail": "Invalid events"})
				return
			}
			in.Events = evs
		}
		if v, ok := raw["enabled"]; ok && string(v) != "null" {
			if json.Unmarshal(v, &in.Enabled) != nil {
				c.JSON(400, gin.H{"detail": "Invalid enabled"})
				return
			}
		}
		if v, ok := raw["language"]; ok && string(v) != "null" {
			if json.Unmarshal(v, &in.Language) != nil {
				c.JSON(400, gin.H{"detail": "Invalid language"})
				return
			}
		}
		if v, ok := raw["description"]; ok && string(v) != "null" {
			var desc string
			if json.Unmarshal(v, &desc) != nil {
				c.JSON(400, gin.H{"detail": "Invalid description"})
				return
			}
			in.Description = &desc
		}
		if v, ok := raw["template_id"]; ok && string(v) != "null" {
			var tid int64
			if json.Unmarshal(v, &tid) != nil {
				c.JSON(400, gin.H{"detail": templates.ErrNotFound.Error()})
				return
			}
			in.TemplateID = &tid
		}
		created, err := store.CreateNotifier(c.Request.Context(), in)
		if err != nil {
			if errors.Is(err, templates.ErrNotFound) || errors.Is(err, notifications.ErrNameExists) {
				c.JSON(400, gin.H{"detail": stripErrPrefix(err)})
				return
			}
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(201, created)
	})

	r.PUT("/api/notifiers/:notifier_id", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("notifier_id"), 10, 64)
		if err != nil {
			c.JSON(422, gin.H{"detail": "Invalid notifier_id"})
			return
		}
		var raw map[string]json.RawMessage
		d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 32768))
		err = d.Decode(&raw)
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			c.JSON(413, gin.H{"detail": "Request body too large"})
			return
		}
		if err != nil || d.Decode(new(any)) != io.EOF || raw == nil {
			c.JSON(422, gin.H{"detail": "Invalid notifier request"})
			return
		}
		var in notifications.UpdateInput
		if v, ok := raw["template_id"]; ok {
			in.HasTemplateID = true
			if string(v) != "null" {
				var tid int64
				if json.Unmarshal(v, &tid) != nil {
					c.JSON(400, gin.H{"detail": templates.ErrNotFound.Error()})
					return
				}
				in.TemplateID = &tid
			}
		}
		if v, ok := raw["type"]; ok {
			var rawType string
			if string(v) != "null" && json.Unmarshal(v, &rawType) != nil {
				c.JSON(400, gin.H{"detail": "Unsupported notifier type"})
				return
			}
			normType, err := notifications.NormalizeType(rawType)
			if err != nil {
				c.JSON(400, gin.H{"detail": err.Error()})
				return
			}
			in.HasType = true
			in.Type = normType
		}
		if v, ok := raw["name"]; ok && string(v) != "null" {
			if json.Unmarshal(v, &in.Name) != nil {
				c.JSON(400, gin.H{"detail": "Invalid name"})
				return
			}
			in.HasName = true
		}
		if v, ok := raw["url"]; ok && string(v) != "null" {
			if json.Unmarshal(v, &in.URL) != nil {
				c.JSON(400, gin.H{"detail": "Invalid url"})
				return
			}
			in.HasURL = true
		}
		if v, ok := raw["events"]; ok && string(v) != "null" {
			var evs []string
			if json.Unmarshal(v, &evs) != nil || evs == nil {
				c.JSON(400, gin.H{"detail": "Invalid events"})
				return
			}
			in.HasEvents = true
			in.Events = evs
		}
		if v, ok := raw["enabled"]; ok && string(v) != "null" {
			if json.Unmarshal(v, &in.Enabled) != nil {
				c.JSON(400, gin.H{"detail": "Invalid enabled"})
				return
			}
			in.HasEnabled = true
		}
		if v, ok := raw["language"]; ok && string(v) != "null" {
			if json.Unmarshal(v, &in.Language) != nil {
				c.JSON(400, gin.H{"detail": "Invalid language"})
				return
			}
			in.HasLanguage = true
		}
		if v, ok := raw["description"]; ok {
			in.HasDescription = true
			if string(v) != "null" {
				var desc string
				if json.Unmarshal(v, &desc) != nil {
					c.JSON(400, gin.H{"detail": "Invalid description"})
					return
				}
				in.Description = &desc
			}
		}
		updated, err := store.UpdateNotifier(c.Request.Context(), id, in)
		if err != nil {
			switch {
			case errors.Is(err, notifications.ErrNotFound):
				c.JSON(404, gin.H{"detail": stripErrPrefix(err)})
			case errors.Is(err, templates.ErrNotFound), errors.Is(err, notifications.ErrNameExists):
				c.JSON(400, gin.H{"detail": stripErrPrefix(err)})
			default:
				c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			}
			return
		}
		c.JSON(200, updated)
	})

	r.DELETE("/api/notifiers/:notifier_id", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("notifier_id"), 10, 64)
		if err != nil {
			c.JSON(422, gin.H{"detail": "Invalid notifier_id"})
			return
		}
		if err := store.DeleteNotifier(c.Request.Context(), id); err != nil {
			if errors.Is(err, notifications.ErrNotFound) {
				c.JSON(404, gin.H{"detail": stripErrPrefix(err)})
				return
			}
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(200, gin.H{"message": "Notifier deleted"})
	})

	r.POST("/api/notifiers/:notifier_id/test", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("notifier_id"), 10, 64)
		if err != nil {
			c.JSON(422, gin.H{"detail": "Invalid notifier_id"})
			return
		}
		item, err := store.GetNotifier(c.Request.Context(), id)
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		if item == nil {
			c.JSON(404, gin.H{"detail": "Notifier not found"})
			return
		}
		if item.URL == "" {
			c.JSON(400, gin.H{"detail": "Webhook URL is missing"})
			return
		}
		msg := "This is a test notification from ReleaseTracker"
		if item.Language == "zh" {
			msg = "这是一条来自 ReleaseTracker 的测试通知"
		}
		payload := map[string]any{
			"event":     "test",
			"name":      item.Name,
			"message":   msg,
			"content":   msg,
			"text":      msg,
			"timestamp": time.Now().UTC().Format(time.RFC3339),
		}
		tz, err := store.SystemTimezone(c.Request.Context())
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		tpl, err := store.GetNotificationTemplate(c.Request.Context(), item.TemplateID)
		if err != nil {
			c.JSON(400, gin.H{"detail": err.Error()})
			return
		}
		testNotifier := *item
		testNotifier.Events = []string{"test"}
		delivered, err := deliverer.Notify(c.Request.Context(), testNotifier, "test", payload, &tpl, "", tz)
		if err != nil || !delivered {
			c.JSON(400, gin.H{"detail": "Webhook test failed"})
			return
		}
		c.JSON(200, gin.H{"message": "Test notification sent successfully"})
	})
}

func stripErrPrefix(err error) string {
	s := err.Error()
	if idx := strings.Index(s, ": "); idx >= 0 {
		return s[idx+2:]
	}
	return s
}
