package version

import (
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/channelrule"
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
		r, err := channelrule.Compile(x.pattern, "")
		if err != nil {
			t.Fatal(err)
		}
		if got, _, err := Rank(cs, r.Include, x.pin); err != nil || got != x.want {
			t.Errorf("%v: got %d want %d", x.tags, got, x.want)
		}
	}
}
