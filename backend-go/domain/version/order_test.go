package version

import (
	"regexp"
	"testing"
)

func TestTagSelection(t *testing.T) {
	cases := []struct {
		tags         []string
		pattern, pin string
		want         int
	}{{[]string{"9", "1.2.3"}, "", "", 1}, {[]string{"2.0.0-alpine", "3.0.0-bookworm"}, "", "", -1}, {[]string{"build-9", "build-10"}, "", "", 1}, {[]string{"a1b2cd7", "latest"}, "", "", -1}, {[]string{"latest"}, "", "latest", 0}, {[]string{"jav-1.2-r2", "jav-1.2-r11"}, `^jav-(?P<version>[\d.]+)-r(?P<revision>\d+)$`, "", 1}, {[]string{"1.2.0", "1.2.0"}, "", "", -1}}
	for _, x := range cases {
		var cs []Candidate
		for i, s := range x.tags {
			cs = append(cs, Candidate{Tag: s, Kind: "container", Identity: string(rune('a' + i))})
		}
		var p *regexp.Regexp
		if x.pattern != "" {
			p = regexp.MustCompile(x.pattern)
		}
		if got := Select(cs, p, x.pin); got != x.want {
			t.Errorf("%v: got %d want %d", x.tags, got, x.want)
		}
	}
}
