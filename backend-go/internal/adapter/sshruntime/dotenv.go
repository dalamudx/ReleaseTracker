package sshruntime

import (
	"regexp"
	"strings"
	"unicode"
)

type envInput struct{ path, text string }

var imageVariable = regexp.MustCompile(`\$(?:\{([A-Za-z_][A-Za-z0-9_]*)(?:(:-|-)([^{}]*))?\}|([A-Za-z_][A-Za-z0-9_]*))`)
var envAssignment = regexp.MustCompile(`^(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=(.*)$`)
var safeTag = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)

func validImage(v string) bool { return len(v) <= 2048 && imageName.MatchString(v) }

// Return offsets in the last defining env file. An externally supplied or shared variable has no single authorized edit location.
func dotenvReplacement(raw, expression, current, target string, files []envInput, process map[string]string) (envInput, int, int, string, error) {
	var bad envInput
	fail := func() (envInput, int, int, string, error) { return bad, 0, 0, "", errImagePlan }
	m := imageVariable.FindAllStringSubmatchIndex(expression, 2)
	if process == nil || len(m) != 1 {
		return fail()
	}
	ix := m[0]
	prefix, suffix := expression[:ix[0]], expression[ix[1]:]
	if strings.Contains(prefix+suffix, "$") {
		return fail()
	}
	i := 2
	if ix[i] < 0 {
		i = 8
	}
	key := expression[ix[i]:ix[i+1]]
	if _, found := process[key]; found {
		return fail()
	}
	uses := 0
	for _, v := range imageVariable.FindAllStringSubmatch(raw, -1) {
		if v[1] == key || v[4] == key {
			uses++
		}
	}
	if uses != 1 {
		return fail()
	}
	var file envInput
	var at, end, count int
	var old string
	for _, f := range files {
		offset, n := 0, 0
		for line := range strings.SplitAfterSeq(f.text, "\n") {
			body := strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
			match := envAssignment.FindStringSubmatch(strings.TrimSpace(body))
			if len(match) > 0 && match[1] == key {
				n++
				file = f
				at = offset + strings.IndexByte(body, '=') + 1
				end = offset + len(body)
				old = strings.TrimSpace(match[2])
			}
			offset += len(line)
		}
		if n > 0 {
			count = n
		}
	}
	if count != 1 || strings.ContainsAny(old, "$\\#") {
		return fail()
	}
	if len(old) >= 2 && (old[0] == '\'' || old[0] == '"') {
		q := old[:1]
		if strings.Count(old, q) != 2 || !strings.HasSuffix(old, q) {
			return fail()
		}
		old = old[1 : len(old)-1]
	} else if strings.ContainsAny(old, "\"'") || strings.IndexFunc(old, unicode.IsSpace) >= 0 {
		return fail()
	}
	if ix[4] >= 0 && expression[ix[4]:ix[5]] == ":-" && old == "" {
		return fail()
	}
	if prefix+old+suffix != current {
		return fail()
	}
	if current == target {
		return file, at, end, old, nil
	}
	rest, ok := strings.CutPrefix(target, prefix)
	if !ok {
		return fail()
	}
	value, ok := strings.CutSuffix(rest, suffix)
	if !ok || !validImage(value) || strings.HasSuffix(prefix, ":") && !safeTag.MatchString(value) {
		return fail()
	}
	return file, at, end, value, nil
}
