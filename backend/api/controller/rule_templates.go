package controller

import (
	"context"
	"errors"
	"strconv"
	"unicode/utf8"

	"github.com/dalamudx/ReleaseTracker/backend/domain/channelrule"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/ruletemplates"
	"github.com/gin-gonic/gin"
)

type ruleTemplateStore interface {
	ListRuleTemplates(context.Context) ([]ruletemplates.Template, error)
	SaveRuleTemplate(context.Context, ruletemplates.Template) (ruletemplates.Template, error)
	DeleteRuleTemplate(context.Context, int64) error
}

type rulePayload struct {
	Include *string   `json:"include_pattern"`
	Exclude *string   `json:"exclude_pattern"`
	Samples []*string `json:"samples"`
}

func ruleSamples(c *gin.Context, input []*string) ([]string, bool) {
	if input == nil || len(input) > 100 {
		c.JSON(422, gin.H{"code": "invalid_samples"})
		return nil, false
	}
	samples := make([]string, len(input))
	for i, tag := range input {
		if tag == nil || utf8.RuneCountInString(*tag) > 256 {
			c.JSON(422, gin.H{"code": "invalid_samples"})
			return nil, false
		}
		samples[i] = *tag
	}
	return samples, true
}

func ruleValidationError(c *gin.Context, err error) {
	code := err.Error()
	if pattern, ok := errors.AsType[*channelrule.Error](err); ok {
		code = pattern.Reason()
	}
	c.JSON(422, gin.H{"code": code})
}

func ruleStoreError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, ruletemplates.ErrNotFound):
		c.JSON(404, gin.H{"code": ruletemplates.ErrNotFound.Error()})
	case errors.Is(err, ruletemplates.ErrNameExists):
		c.JSON(409, gin.H{"code": ruletemplates.ErrNameExists.Error()})
	default:
		c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
	}
}

func RegisterRuleTemplates(r gin.IRoutes, store ruleTemplateStore, access identity.Access) {
	const path = "/api/rule-templates"
	r.GET(path, ReadAccess(access, true), func(c *gin.Context) {
		items, err := store.ListRuleTemplates(c.Request.Context())
		if err != nil {
			ruleStoreError(c, err)
			return
		}
		c.JSON(200, gin.H{"items": items})
	})
	r.POST(path+"/test", PreviewAccess(access), func(c *gin.Context) {
		var in rulePayload
		if !decodeStrictJSON(c, &in) {
			return
		}
		if in.Include == nil || in.Exclude == nil {
			c.JSON(422, gin.H{"code": "invalid_rule_template"})
			return
		}
		samples, ok := ruleSamples(c, in.Samples)
		if !ok {
			return
		}
		rule := ruletemplates.Rule{Include: *in.Include, Exclude: *in.Exclude, Samples: samples}
		results, err := rule.Test()
		if err != nil {
			ruleValidationError(c, err)
			return
		}
		c.JSON(200, gin.H{"results": results})
	})

	write := func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		var t ruletemplates.Template
		status := 201
		if c.Request.Method != "POST" {
			id, err := strconv.ParseInt(c.Param("id"), 10, 64)
			if err != nil || id <= 0 {
				c.JSON(422, gin.H{"code": "invalid_template_id"})
				return
			}
			if c.Request.Method == "DELETE" {
				if err := store.DeleteRuleTemplate(c.Request.Context(), id); err != nil {
					ruleStoreError(c, err)
					return
				}
				c.JSON(200, gin.H{"deleted": true})
				return
			}
			t.ID, status = id, 200
		}
		var in struct {
			Name        string    `json:"name"`
			Description *string   `json:"description"`
			Pattern     *string   `json:"pattern"`
			Samples     []*string `json:"samples"`
		}
		if !decodeStrictJSON(c, &in) {
			return
		}
		if in.Description == nil || in.Pattern == nil {
			c.JSON(422, gin.H{"code": "invalid_rule_template"})
			return
		}
		samples, ok := ruleSamples(c, in.Samples)
		if !ok {
			return
		}
		t.Name, t.Description, t.Pattern, t.Samples = in.Name, *in.Description, *in.Pattern, samples
		if err := t.Validate(); err != nil {
			ruleValidationError(c, err)
			return
		}
		saved, err := store.SaveRuleTemplate(c.Request.Context(), t)
		if err != nil {
			ruleStoreError(c, err)
			return
		}
		c.JSON(status, saved)
	}
	r.POST(path, write)
	r.PUT(path+"/:id", write)
	r.DELETE(path+"/:id", write)
}
