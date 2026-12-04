// Package channelrule compiles the released Python tag-pattern dialect without a Python runtime.
package channelrule

import (
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dlclark/regexp2"
	py "github.com/magnetde/starlark-re/regex"
)

// The fallback backend copies this default on construction. Set it once before serving requests.
func init() { regexp2.DefaultMatchTimeout = 100 * time.Millisecond }

var namedGroup = regexp.MustCompile(`\(\?<([A-Za-z_][\pL\pN_]*)>`)

func Normalize(s string) string { return namedGroup.ReplaceAllString(s, `(?P<${1}>`) }

type Error struct{ Field, Problem string }

func (e *Error) Error() string { return e.Field + ": " + e.Problem }

func (e *Error) Reason() string {
	if e.Problem == "pattern evaluation limit reached" {
		return "pattern_evaluation_limit"
	}
	return "invalid_" + e.Field
}

type Pattern struct{ search, full py.Engine }
type Rules struct{ Include, Exclude *Pattern }

func Compile(include, exclude string) (Rules, error) {
	var r Rules
	for i, s := range []string{include, exclude} {
		if s == "" {
			continue
		}
		p, err := compile(Normalize(s), i == 0)
		if err != nil {
			return Rules{}, &Error{[]string{"include_pattern", "exclude_pattern"}[i], err.Error()}
		}
		if i == 0 {
			r.Include = p
		} else {
			r.Exclude = p
		}
	}
	return r, nil
}

func compile(s string, extract bool) (*Pattern, error) {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > 512 {
		return nil, errors.New("invalid channel pattern length or encoding")
	}
	if strings.IndexFunc(s, func(r rune) bool { return r < 32 }) >= 0 {
		return nil, errors.New("control character in channel pattern")
	}
	e, tree, err := py.Compile(s, true, py.FlagDebug, true)
	if err != nil {
		// RE2 also rejects some valid nested bounded repeats. The Python parser still runs on fallback.
		e, tree, err = py.Compile(s, true, py.FlagDebug|py.FlagFallback, true)
	}
	if err != nil {
		return nil, errors.New("invalid regular expression syntax")
	}
	if err = validateTree(tree); err != nil {
		return nil, err
	}
	p := &Pattern{search: e}
	if extract && e.SubexpIndex("version") >= 0 {
		// Fullmatch must backtrack to an alternative that consumes the whole input. Preserve leading global flags.
		suffix := `)\Z`
		if e.Flags()&py.FlagVerbose != 0 {
			suffix = "\n" + suffix
		}
		for pos := 0; ; {
			p.full, _, err = py.Compile(s[:pos]+`\A(?:`+s[pos:]+suffix, true, py.FlagFallback, true)
			if err == nil {
				break
			}
			n := strings.IndexByte(s[pos:], ')')
			if n < 0 {
				return nil, errors.New("cannot compile full-match expression")
			}
			pos += n + 1
			// Only move the wrapper past leading zero-width global flags and comments, never past a capture or alternative.
			if !globalPrefix.MatchString(s[:pos]) {
				return nil, errors.New("cannot compile full-match expression")
			}
		}
	}
	return p, nil
}

var globalPrefix = regexp.MustCompile(`^(?:(?:\(\?[aimsux]+\)|\(\?#[^)]*\)|\s|#[^\n]*\n)+)$`)

func (p *Pattern) Extracts() bool { return p != nil && p.full != nil }
func (p *Pattern) Extract(s string) (string, string, error) {
	m, err := p.full.BuildInput(s, len(s)).Find(0, false, nil)
	if err != nil {
		return "", "", &Error{"include_pattern", "pattern evaluation limit reached"}
	}
	if m == nil {
		return "", "", nil
	}
	field := func(name string) string {
		i := p.full.SubexpIndex(name)
		if i < 0 || 2*i+1 >= len(m) || m[2*i] < 0 {
			return ""
		}
		return s[m[2*i]:m[2*i+1]]
	}
	return field("version"), field("revision"), nil
}
func (r Rules) Accepts(s string) (bool, error) {
	for i, p := range []*Pattern{r.Include, r.Exclude} {
		if p == nil {
			continue
		}
		m, err := p.search.BuildInput(s, len(s)).Find(0, false, nil)
		if err != nil {
			return false, &Error{[]string{"include_pattern", "exclude_pattern"}[i], "pattern evaluation limit reached"}
		}
		if (m != nil) == (i == 1) {
			return false, nil
		}
	}
	return true, nil
}
