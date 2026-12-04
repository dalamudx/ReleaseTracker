package controller

import (
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
	"slices"
	"unicode/utf8"
)

func VersionPreview(c *gin.Context) {
	var in struct {
		Channel *struct {
			Name    string  `json:"name"`
			Type    *string `json:"type"`
			Include string  `json:"include_pattern"`
			Exclude string  `json:"exclude_pattern"`
			Enabled *bool   `json:"enabled"`
		} `json:"channel"`
		Tags []*string `json:"tags"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 512<<10))
	bad := func(msg string) { c.JSON(422, gin.H{"detail": msg}) }
	if err := dec.Decode(&in); err != nil {
		var big *http.MaxBytesError
		if errors.As(err, &big) {
			c.JSON(413, gin.H{"detail": "Request body too large"})
			return
		}
		bad("Invalid version preview payload")
		return
	}
	if err := dec.Decode(new(any)); err != io.EOF || in.Channel == nil || !slices.Contains([]string{"stable", "prerelease", "beta", "canary"}, in.Channel.Name) || in.Tags == nil || len(in.Tags) > 100 {
		bad("Invalid version preview payload")
		return
	}
	ch := in.Channel
	typ := ""
	if ch.Type != nil {
		typ = *ch.Type
		if typ != "release" && typ != "prerelease" {
			bad("Invalid channel type")
			return
		}
	}
	tags := make([]string, len(in.Tags))
	for i, s := range in.Tags {
		if s == nil || utf8.RuneCountInString(*s) > 256 {
			bad("Invalid preview tag")
			return
		}
		tags[i] = *s
	}
	out, err := selection.PreviewTags(tags, typ, ch.Include, ch.Exclude)
	if err != nil {
		bad(err.Error())
		return
	}
	c.JSON(200, out)
}
