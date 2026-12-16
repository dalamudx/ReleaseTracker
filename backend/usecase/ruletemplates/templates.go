package ruletemplates

import (
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/dalamudx/ReleaseTracker/backend/domain/channelrule"
)

var (
	ErrNameExists = errors.New("rule_template_name_exists")
	ErrNotFound   = errors.New("rule_template_not_found")
)

type Rule struct {
	Include string   `json:"include_pattern"`
	Exclude string   `json:"exclude_pattern"`
	Samples []string `json:"samples"`
}

type Template struct {
	ID          int64    `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Pattern     string   `json:"pattern"`
	Samples     []string `json:"samples"`
}

type Result struct {
	Tag      string `json:"tag"`
	Matched  bool   `json:"matched"`
	Reason   string `json:"reason,omitempty"`
	Version  string `json:"version,omitempty"`
	Revision string `json:"revision,omitempty"`
}

func (t *Template) Validate() error {
	t.Name = strings.TrimSpace(t.Name)
	if t.Name == "" {
		return errors.New("name_required")
	}
	if utf8.RuneCountInString(t.Name) > 80 {
		return errors.New("name_too_long")
	}
	if strings.TrimSpace(t.Pattern) == "" {
		return errors.New("pattern_required")
	}
	_, err := channelrule.Compile(t.Pattern, "")
	if err != nil {
		return errors.New("invalid_pattern")
	}
	return nil
}

func (r Rule) Test() ([]Result, error) {
	rules, err := channelrule.Compile(r.Include, r.Exclude)
	if err != nil {
		return nil, err
	}
	// Keep the engine's include-first order and report which filter rejected the tag.
	include := channelrule.Rules{Include: rules.Include}
	exclude := channelrule.Rules{Exclude: rules.Exclude}
	results := make([]Result, len(r.Samples))
	for i, tag := range r.Samples {
		result := &results[i]
		result.Tag = tag
		if ok, err := include.Accepts(tag); err != nil {
			return nil, err
		} else if !ok {
			result.Reason = "not_included"
			continue
		}
		if ok, err := exclude.Accepts(tag); err != nil {
			return nil, err
		} else if !ok {
			result.Reason = "excluded"
			continue
		}
		result.Matched = true
		result.Version, result.Revision, err = rules.Include.Extract(tag)
		if err != nil {
			return nil, err
		}
	}
	return results, nil
}
