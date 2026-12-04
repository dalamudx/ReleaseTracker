package webhook

import "slices"

type Config struct {
	Release   bool     `json:"release_published"`
	Workflow  bool     `json:"workflow_success"`
	Branches  []string `json:"branches"`
	Workflows []string `json:"workflows"`
	Linked    []int64  `json:"linked_source_ids"`
}

func (c Config) Reason(e Event) string {
	switch e.Kind {
	case "ignored":
		return "unsupported_event"
	case "ping":
		return "ping"
	case "release":
		if !c.Release {
			return "event_disabled"
		}
		return ""
	case "workflow":
		if !c.Workflow {
			return "event_disabled"
		}
	default:
		return "unsupported_event"
	}
	for _, f := range []struct {
		name, value string
		patterns    []string
	}{{"branches", e.Branch, c.Branches}, {"workflows", e.Workflow, c.Workflows}} {
		if len(f.patterns) == 0 {
			continue
		}
		if f.value == "" {
			return f.name + "_unavailable"
		}
		if !slices.ContainsFunc(f.patterns, func(p string) bool { return glob(p, f.value) }) {
			return f.name + "_mismatch"
		}
	}
	return ""
}

// Python fnmatchcase treats slash and backslash as ordinary characters, unlike path.Match.
func glob(pattern, value string) bool {
	p := []rune(pattern)
	type token struct {
		kind    rune
		literal rune
		class   []rune
		neg     bool
	}
	var ts []token
	for i := 0; i < len(p); i++ {
		t := token{kind: 'l', literal: p[i]}
		switch p[i] {
		case '*', '?':
			t.kind = p[i]
		case '[':
			j := i + 1
			if j < len(p) && p[j] == '!' {
				t.neg = true
				j++
			}
			start := j
			if j < len(p) && p[j] == ']' {
				j++
			}
			for j < len(p) && p[j] != ']' {
				j++
			}
			if j < len(p) {
				t.kind = 'c'
				t.class = p[start:j]
				i = j
			}
		}
		ts = append(ts, t)
	}
	i, star, back := 0, -1, 0
	v := []rune(value)
	for j := 0; j < len(v); {
		if i < len(ts) {
			t := ts[i]
			if t.kind == '*' {
				star, back = i, j
				i++
				continue
			}
			ok := t.kind == '?' || t.kind == 'l' && t.literal == v[j]
			if t.kind == 'c' {
				for k := 0; k < len(t.class); k++ {
					if k+2 < len(t.class) && t.class[k+1] == '-' {
						ok = ok || t.class[k] <= v[j] && v[j] <= t.class[k+2]
						k += 2
					} else {
						ok = ok || t.class[k] == v[j]
					}
				}
				ok = ok != t.neg
			}
			if ok {
				i++
				j++
				continue
			}
		}
		if star < 0 {
			return false
		}
		back++
		j = back
		i = star + 1
	}
	for i < len(ts) && ts[i].kind == '*' {
		i++
	}
	return i == len(ts)
}
