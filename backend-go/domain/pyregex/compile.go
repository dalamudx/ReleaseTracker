// Package pyregex compiles the Python regular expressions used by saved configuration.
package pyregex

import (
	"github.com/dlclark/regexp2"
	py "github.com/magnetde/starlark-re/regex"
	"strings"
	"time"
)

// The fallback backend copies this default at compile time.
func init() { regexp2.DefaultMatchTimeout = 100 * time.Millisecond }

func Compile(pattern string, flags uint32) (py.Engine, string, error) {
	// starlark-re 0.1.4 tokenizes a literal U+FFFD as three separate bytes.
	if strings.ContainsRune(pattern, '\uFFFD') {
		var out strings.Builder
		escaped := false
		for _, r := range pattern {
			if r == '\uFFFD' {
				if !escaped {
					out.WriteByte('\\')
				}
				out.WriteString("ufffd")
			} else {
				out.WriteRune(r)
			}
			escaped = r == '\\' && !escaped
		}
		pattern = out.String()
	}
	e, tree, err := py.Compile(pattern, true, flags, true)
	if err != nil && flags&py.FlagFallback == 0 {
		return py.Compile(pattern, true, flags|py.FlagFallback, true)
	}
	return e, tree, err
}
