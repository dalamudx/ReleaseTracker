// Package version compares the 1.1.19 selection keys, not publication timestamps.
package version

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

var semver = regexp.MustCompile(`^(0|[1-9]\p{Nd}*)\.(0|[1-9]\p{Nd}*)\.(0|[1-9]\p{Nd}*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)
var pep = regexp.MustCompile(`(?i)^v?(?:(\d+)!)?(\d+(?:\.\d+)*)(?:[-_.]?(alpha|a|beta|b|preview|pre|rc|c)[-_.]?(\d*))?(?:-(\d+)|[-_.]?(post|r|rev)[-_.]?(\d*))?(?:[-_.]?(dev)[-_.]?(\d*))?(?:\+[a-z0-9]+(?:[-_.][a-z0-9]+)*)?$`)

// Decimal strings preserve numbers larger than a machine word.
func number(s string) string {
	if s = strings.TrimLeft(s, "0"); s != "" {
		return s
	}
	return "0"
}
func numericCmp(a, b string) int {
	if c := cmp.Compare(len(a), len(b)); c != 0 {
		return c
	}
	return strings.Compare(a, b)
}
func isNumber(s string) bool { return s != "" && strings.Trim(s, "0123456789") == "" }

// Python's SemVer pattern allows Unicode decimal digits after an ASCII leading digit.
func decimalASCII(r rune) rune {
	if r < utf8.RuneSelf {
		return r
	}
	for _, t := range unicode.Digit.R16 {
		if uint32(t.Lo) <= uint32(r) && uint32(r) <= uint32(t.Hi) {
			return '0' + (r-rune(t.Lo))/rune(t.Stride)%10
		}
	}
	for _, t := range unicode.Digit.R32 {
		if t.Lo <= uint32(r) && uint32(r) <= t.Hi {
			return '0' + (r-rune(t.Lo))/rune(t.Stride)%10
		}
	}
	return r
}

type Version struct {
	epoch   string
	release []string
	pre     []string
	post    string
}

func (v Version) Prerelease() bool { return len(v.pre) != 0 }

func (v Version) InUpdateRange(next Version, policy string) bool {
	return len(v.release) >= 2 && len(next.release) >= 2 && v.Compare(next) <= 0 && v.release[0] == next.release[0] && (policy == "minor" || policy == "patch" && v.release[1] == next.release[1])
}

// Parse follows the release's SemVer-first rule; an invalid numeric prerelease does not fall through to PEP 440.
func Parse(s string) (Version, bool) {
	s = strings.TrimSpace(s)
	for _, prefix := range []string{"version/", "release/"} {
		if strings.HasPrefix(strings.ToLower(s), prefix) {
			s = s[len(prefix):]
			break
		}
	}
	if len(s) > 1 && s[0] == 'v' && s[1] >= '0' && s[1] <= '9' {
		s = s[1:]
	}
	if m := semver.FindStringSubmatch(s); m != nil {
		v := Version{epoch: "0", release: m[1:4], post: "0"}
		for i, s := range v.release {
			v.release[i] = strings.Map(decimalASCII, s)
		}
		if m[4] != "" {
			v.pre = strings.Split(m[4], ".")
			for _, id := range v.pre {
				if isNumber(id) && len(id) > 1 && id[0] == '0' {
					return Version{}, false
				}
			}
		}
		return v, true
	}
	s = strings.TrimSpace(s)
	if len(s) != utf8.RuneCountInString(s) {
		return Version{}, false
	}
	m := pep.FindStringSubmatch(s)
	if m == nil {
		return Version{}, false
	}
	v := Version{epoch: number(m[1]), release: strings.Split(m[2], "."), post: number(m[5] + m[7])}
	for i := range v.release {
		v.release[i] = number(v.release[i])
	}
	for len(v.release) > 3 && v.release[len(v.release)-1] == "0" {
		v.release = v.release[:len(v.release)-1]
	}
	for len(v.release) < 3 {
		v.release = append(v.release, "0")
	}
	if m[3] != "" {
		label := strings.ToLower(m[3])
		switch label {
		case "a":
			label = "alpha"
		case "b":
			label = "beta"
		case "pre", "preview", "c":
			label = "rc"
		}
		v.pre = []string{label, number(m[4])}
	}
	if m[8] != "" {
		v.pre = append(v.pre, "dev", number(m[9]))
	}
	return v, true
}
func (a Version) Compare(b Version) int {
	if c := numericCmp(a.epoch, b.epoch); c != 0 {
		return c
	}
	if c := slices.CompareFunc(a.release, b.release, numericCmp); c != 0 {
		return c
	}
	if (a.pre == nil) != (b.pre == nil) {
		if a.pre == nil {
			return 1
		}
		return -1
	}
	if a.pre == nil {
		return numericCmp(a.post, b.post)
	}
	return slices.CompareFunc(a.pre, b.pre, func(x, y string) int {
		xn, yn := isNumber(x), isNumber(y)
		switch {
		case xn && yn:
			return numericCmp(x, y)
		case xn:
			return -1
		case yn:
			return 1
		default:
			return strings.Compare(x, y)
		}
	})
}
