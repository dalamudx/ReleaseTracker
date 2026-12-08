package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/templates"
	"github.com/gin-gonic/gin"
)

type templateStore interface {
	ListNotificationTemplates(context.Context) ([]templates.Template, error)
	SaveNotificationTemplate(context.Context, templates.Template, *int64) (templates.Template, error)
	DeleteNotificationTemplate(context.Context, int64) error
	SystemTimezone(context.Context) (string, error)
}

func decodeTemplateInput(c *gin.Context, extra func(map[string]json.RawMessage) bool) (templates.Template, bool) {
	var raw map[string]json.RawMessage
	d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 131072))
	err := d.Decode(&raw)
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		c.JSON(413, gin.H{"detail": "Request body too large"})
		return templates.Template{}, false
	}
	if err != nil || d.Decode(new(any)) != io.EOF || raw == nil {
		c.JSON(422, gin.H{"detail": "Invalid template request"})
		return templates.Template{}, false
	}
	tpl := templates.Template{
		Title:        templates.DefaultTitle,
		Body:         templates.DefaultBody,
		Translations: map[string]map[string]string{},
		Revision:     1,
	}
	vName, ok := raw["name"]
	if !ok || json.Unmarshal(vName, &tpl.Name) != nil {
		c.JSON(422, gin.H{"detail": "name_required"})
		return templates.Template{}, false
	}
	if v, ok := raw["title"]; ok && string(v) != "null" {
		if json.Unmarshal(v, &tpl.Title) != nil {
			c.JSON(422, gin.H{"detail": "invalid_title"})
			return templates.Template{}, false
		}
	}
	if v, ok := raw["body"]; ok && string(v) != "null" {
		if json.Unmarshal(v, &tpl.Body) != nil {
			c.JSON(422, gin.H{"detail": "invalid_body"})
			return templates.Template{}, false
		}
	}
	if v, ok := raw["translations"]; ok && string(v) != "null" {
		var rawLangs map[string]json.RawMessage
		if json.Unmarshal(v, &rawLangs) != nil || rawLangs == nil {
			c.JSON(422, gin.H{"detail": "invalid_translations"})
			return templates.Template{}, false
		}
		trans := make(map[string]map[string]string, len(rawLangs))
		for lang, lv := range rawLangs {
			var entries map[string]string
			if string(lv) == "null" || json.Unmarshal(lv, &entries) != nil || entries == nil {
				c.JSON(422, gin.H{"detail": "invalid_translations"})
				return templates.Template{}, false
			}
			trans[lang] = entries
		}
		tpl.Translations = trans
	}
	if v, ok := raw["revision"]; ok && string(v) != "null" {
		if json.Unmarshal(v, &tpl.Revision) != nil {
			c.JSON(422, gin.H{"detail": "invalid_revision"})
			return templates.Template{}, false
		}
	}
	if err := templates.ValidateInput(&tpl); err != nil {
		c.JSON(422, gin.H{"detail": err.Error()})
		return templates.Template{}, false
	}
	if extra != nil && !extra(raw) {
		return templates.Template{}, false
	}
	return tpl, true
}

func RegisterNotificationTemplates(r gin.IRoutes, store templateStore, access identity.Access, renderer templates.Renderer) {
	r.GET("/api/notification-templates", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		items, err := store.ListNotificationTemplates(c.Request.Context())
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(200, gin.H{
			"items":   items,
			"builtin": templates.Builtin(),
			"events":  templates.Events,
		})
	})

	r.POST("/api/notification-templates/preview", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		event, lang, channel, scenario := "new_release", "en", "wecom", "normal"
		tpl, ok := decodeTemplateInput(c, func(raw map[string]json.RawMessage) bool {
			if v, ok := raw["event"]; ok && string(v) != "null" {
				if json.Unmarshal(v, &event) != nil {
					c.JSON(422, gin.H{"detail": "unsupported_notification_event"})
					return false
				}
			}
			if v, ok := raw["language"]; ok && string(v) != "null" {
				if json.Unmarshal(v, &lang) != nil || (lang != "zh" && lang != "en") {
					c.JSON(422, gin.H{"detail": "unsupported_language"})
					return false
				}
			}
			if v, ok := raw["channel"]; ok && string(v) != "null" {
				if json.Unmarshal(v, &channel) != nil {
					c.JSON(422, gin.H{"detail": "unsupported_channel"})
					return false
				}
				switch channel {
				case "wecom", "feishu", "dingtalk", "discord", "slack", "telegram", "webhook":
				default:
					c.JSON(422, gin.H{"detail": "unsupported_channel"})
					return false
				}
			}
			if v, ok := raw["scenario"]; ok && string(v) != "null" {
				if json.Unmarshal(v, &scenario) != nil {
					c.JSON(422, gin.H{"detail": "unsupported_scenario"})
					return false
				}
				switch scenario {
				case "normal", "timeout", "no_healthcheck", "unchecked", "many", "container":
				default:
					c.JSON(422, gin.H{"detail": "unsupported_scenario"})
					return false
				}
			}
			return true
		})
		if !ok {
			return
		}
		if !templates.IsValidEvent(event) {
			c.JSON(422, gin.H{"detail": "unsupported_notification_event"})
			return
		}
		tz, err := store.SystemTimezone(c.Request.Context())
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		msg, err := templates.RenderNotification(c.Request.Context(), renderer, event, templates.SamplePayload(event, scenario), lang, &tpl, channel, true, "", tz)
		if err != nil {
			if errors.Is(err, templates.ErrRender) {
				c.JSON(422, gin.H{"detail": err.Error()})
				return
			}
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(200, msg)
	})

	saveHandler := func(c *gin.Context, id *int64) {
		tpl, ok := decodeTemplateInput(c, nil)
		if !ok {
			return
		}
		if err := templates.ValidateTemplate(c.Request.Context(), renderer, tpl); err != nil {
			if errors.Is(err, templates.ErrRender) {
				c.JSON(422, gin.H{"detail": err.Error()})
				return
			}
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		saved, err := store.SaveNotificationTemplate(c.Request.Context(), tpl, id)
		if err != nil {
			if errors.Is(err, templates.ErrConflict) || errors.Is(err, templates.ErrNameExists) || errors.Is(err, templates.ErrNotFound) {
				c.JSON(409, gin.H{"detail": err.Error()})
				return
			}
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		code := 200
		if id == nil {
			code = 201
		}
		c.JSON(code, saved)
	}

	r.POST("/api/notification-templates", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		saveHandler(c, nil)
	})

	r.PUT("/api/notification-templates/:template_id", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("template_id"), 10, 64)
		if err != nil {
			c.JSON(422, gin.H{"detail": "Invalid template_id"})
			return
		}
		saveHandler(c, &id)
	})

	r.DELETE("/api/notification-templates/:template_id", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("template_id"), 10, 64)
		if err != nil {
			c.JSON(422, gin.H{"detail": "Invalid template_id"})
			return
		}
		if err := store.DeleteNotificationTemplate(c.Request.Context(), id); err != nil {
			if errors.Is(err, templates.ErrNotFound) || errors.Is(err, templates.ErrInUse) {
				c.JSON(409, gin.H{"detail": err.Error()})
				return
			}
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(200, gin.H{"deleted": true})
	})
}
