package discovery

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var notesVersion = regexp.MustCompile(`^v?([\p{Nd}]+)\.([\p{Nd}]+)(?:\.([\p{Nd}]+))?(?:[-+][0-9A-Za-z.-]+)?$`)
var notesField = regexp.MustCompile(`^(tag|version|major|minor|patch)(?:\[([0-9]+)\])?(?:!([sra]))?$`)
var notesFormat = regexp.MustCompile(`^(?:(.?)([<>^]))?(0?)([0-9]*)(?:\.([0-9]+))?s?$`)
var errNotesTemplate = errors.New("invalid_changelog_template")

const notesLimit = 8192

// Templates receive only string values, never interpreter or application objects.
func RenderNotesTemplate(t string, r Release) (string, error) {
	tag, v := strings.TrimSpace(r.Tag), strings.TrimSpace(r.Version)
	if v == "" {
		v = strings.TrimLeft(tag, "v")
	}
	m := notesVersion.FindStringSubmatch(v)
	if m == nil {
		m = notesVersion.FindStringSubmatch(tag)
	}
	if m == nil {
		m = make([]string, 4)
	}
	parts := map[string]string{"tag": tag, "version": v, "major": m[1], "minor": m[2], "patch": m[3]}
	return renderNotes(t, parts, 0)
}
func renderNotes(t string, parts map[string]string, depth int) (string, error) {
	if len(t) > notesLimit || depth > 1 {
		return "", errNotesTemplate
	}
	var b strings.Builder
	for i := 0; i < len(t); {
		if b.Len() >= notesLimit {
			return "", errNotesTemplate
		}
		c := t[i]
		if c != '{' && c != '}' {
			b.WriteByte(c)
			i++
			continue
		}
		if i+1 < len(t) && t[i+1] == c {
			b.WriteByte(c)
			i += 2
			continue
		}
		if c == '}' {
			return "", errNotesTemplate
		}
		j, n := i+1, 1
		for ; j < len(t); j++ {
			if t[j] == '{' {
				n++
			}
			if t[j] == '}' {
				n--
				if n == 0 {
					break
				}
			}
		}
		if j == len(t) {
			return "", errNotesTemplate
		}
		field, spec, _ := strings.Cut(t[i+1:j], ":")
		f := notesField.FindStringSubmatch(field)
		if f == nil {
			return "", errNotesTemplate
		}
		value := parts[f[1]]
		if len(value) > notesLimit {
			return "", errNotesTemplate
		}
		if f[2] != "" {
			idx, e := strconv.Atoi(f[2])
			rs := []rune(value)
			if e != nil || idx >= len(rs) {
				return "", errNotesTemplate
			}
			value = string(rs[idx])
		}
		if f[3] == "r" || f[3] == "a" {
			value = notesRepr(value, f[3] == "a")
		}
		if strings.ContainsAny(spec, "{}") {
			var e error
			spec, e = renderNotes(spec, parts, depth+1)
			if e != nil {
				return "", e
			}
		}
		value, e := formatNotesValue(value, spec)
		if e != nil || len(value) > notesLimit-b.Len() {
			return "", errNotesTemplate
		}
		b.WriteString(value)
		i = j + 1
	}
	return b.String(), nil
}

// Python repr/ascii for strings; unlike Go %q, the surrounding quotes depend on the contents.
func notesRepr(s string, ascii bool) string {
	quote := '\''
	if strings.ContainsRune(s, quote) && !strings.ContainsRune(s, '"') {
		quote = '"'
	}
	var b strings.Builder
	b.WriteRune(quote)
	for _, r := range s {
		switch {
		case r == quote || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case !unicode.IsPrint(r) || ascii && r > 127:
			if r <= 255 {
				fmt.Fprintf(&b, `\x%02x`, r)
			} else if r <= 65535 {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				fmt.Fprintf(&b, `\U%08x`, r)
			}
		default:
			b.WriteRune(r)
		}
	}
	b.WriteRune(quote)
	return b.String()
}
func formatNotesValue(value, spec string) (string, error) {
	if spec == "" {
		return value, nil
	}
	m := notesFormat.FindStringSubmatch(spec)
	if m == nil {
		return "", errNotesTemplate
	}
	fill, align := m[1], m[2]
	if fill == "" {
		fill = " "
		if m[3] == "0" {
			fill = "0"
		}
	}
	parse := func(s string) (int, error) {
		if s == "" {
			return 0, nil
		}
		v, e := strconv.Atoi(s)
		if e != nil || v > notesLimit {
			return 0, errNotesTemplate
		}
		return v, nil
	}
	width, e := parse(m[4])
	if e != nil {
		return "", e
	}
	if m[5] != "" {
		n, e := parse(m[5])
		if e != nil {
			return "", e
		}
		s := []rune(value)
		value = string(s[:min(n, len(s))])
	}
	pads := max(0, width-utf8.RuneCountInString(value))
	if pads*len(fill)+len(value) > notesLimit {
		return "", errNotesTemplate
	}
	left := 0
	switch align {
	case ">":
		left = pads
	case "^":
		left = pads / 2
	}
	return strings.Repeat(fill, left) + value + strings.Repeat(fill, pads-left), nil
}
