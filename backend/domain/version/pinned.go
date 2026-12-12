package version

import (
	"regexp"
	"strings"
)

var pinnedPattern = regexp.MustCompile(`^\^((?:[A-Za-z0-9_:/-]|\\[.+])+)\$$`)

func PinnedAlias(pattern string) string {
	m := pinnedPattern.FindStringSubmatch(pattern)
	if m == nil {
		return ""
	}
	return strings.NewReplacer(`\.`, ".", `\+`, "+").Replace(m[1])
}
