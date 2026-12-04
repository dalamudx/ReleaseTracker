package discovery

import (
	"errors"
	"regexp"
	"strings"
)

type NotesConfig struct {
	Source      string `json:"source"`
	SourceKey   string `json:"changelog_source_key"`
	Path        string `json:"path_template"`
	RefStrategy string `json:"ref_strategy"`
	Ref         string `json:"ref"`
	Extraction  string `json:"extraction_mode"`
	Heading     string `json:"version_heading_template"`
	Subheading  string `json:"subheading_prefix"`
}

var heading = regexp.MustCompile(`^(#{1,6})[\s\p{Z}]+(.+?)\s*$`)
var bracketed = regexp.MustCompile(`^\[([^\]]+)\].*$`)
var annotation = regexp.MustCompile(`[\s\p{Z}]+[-–][\s\p{Z}]+|[\s\p{Z}]+\(`)
var lineBreak = regexp.MustCompile(`\r\n|[\n\r\v\f\x1c-\x1e\x{85}\x{2028}\x{2029}]`)

func headingText(s string) string {
	s = bracketed.ReplaceAllString(strings.TrimSpace(s), "$1")
	if loc := annotation.FindStringIndex(s); loc != nil {
		s = s[:loc[0]]
	}
	return strings.Trim(strings.TrimSpace(s), "[]")
}
func (n NotesConfig) Extract(body string, r Release) (string, error) {
	if n.Extraction == "whole_file" {
		if text := strings.TrimSpace(body); text != "" {
			return text, nil
		}
		return "", errors.New("changelog_empty")
	}
	if n.Extraction != "" && n.Extraction != "version_section" && n.Extraction != "version_section_from_subheading" {
		return "", errors.New("invalid_changelog_mode")
	}
	var target string
	if n.Heading != "" {
		expected, e := RenderNotesTemplate(n.Heading, r)
		if e != nil {
			return "", e
		}
		expected = strings.TrimSpace(expected)
		if m := heading.FindStringSubmatch(expected); m != nil {
			expected = m[2]
		}
		target = headingText(expected)
	}
	lines := lineBreak.Split(body, -1)
	start, end, level := -1, len(lines), 0
	sub := -1
	tag, v := strings.TrimSpace(r.Tag), strings.TrimSpace(r.Version)
	choices := map[string]bool{tag: true, v: true, strings.TrimPrefix(tag, "v"): true}
	if v != "" {
		choices["v"+v] = true
	}
	delete(choices, "")
	prefix := strings.ToLower(strings.TrimSpace(n.Subheading))
	for i, line := range lines {
		m := heading.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if start < 0 {
			title := headingText(m[2])
			if (n.Heading != "" && title != target) || (n.Heading == "" && !choices[title] && !choices[strings.TrimSpace(m[2])]) {
				continue
			}
			start, level = i, len(m[1])
		} else if len(m[1]) <= level {
			end = i
			break
		}
		if sub < 0 && prefix != "" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(m[2])), prefix) {
			sub = i
		}
	}
	if start < 0 {
		return "", errors.New("changelog_section_missing")
	}
	if n.Extraction == "version_section_from_subheading" {
		if sub < 0 {
			return "", errors.New("changelog_subheading_missing")
		}
		start = sub
	}
	return strings.TrimSpace(strings.Join(lines[start:end], "\n")), nil
}
