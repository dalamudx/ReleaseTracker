package channelrule

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestReleasedPatterns(t *testing.T) {
	data, err := os.ReadFile("../../../compat/candidates/channel_patterns.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Exclude  string
		Tags, Evidence []string
		Status         int `json:"preview_status"`
	}
	if err = json.Unmarshal(data, &cases); err != nil || len(cases) != 6 {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			r, err := Compile("", c.Exclude)
			if c.Status == 422 {
				var pe *Error
				if !errors.As(err, &pe) || pe.Field != "exclude_pattern" {
					t.Fatalf("expected field error: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, tag := range c.Tags {
				yes, err := r.Accepts(tag)
				if err != nil || yes != slices.Contains(c.Evidence, tag) {
					t.Fatalf("%s: %v, %v", tag, yes, err)
				}
			}
		})
	}
}
func TestReleasePolicy(t *testing.T) {
	for _, s := range []string{strings.Repeat("x", 513), strings.Repeat("(", 13) + "x" + strings.Repeat(")", 13), "x\t", `(a+)+`, `(a)(?:\1x)+`, `a{257,}`, `(?<=a+)b`, `(?<=aa|b)c`, `(?<v>a)(?P<v>b)`, `\p{L}`, `[`} {
		if _, err := Compile(s, ""); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
	for _, s := range []string{`(?:[0-9]+\.)+[0-9]+`, `\{300\}`, `[{300}]`, `a{256}`, `(?<=ab|cd)e`, `(?P<v>ab)(?<=\1)e`, `(?<=\d{2})x`, `(x)?(?(1)x|y)`, strings.Repeat("é", 512)} {
		if _, err := Compile(s, ""); err != nil {
			t.Errorf("%q: %v", s, err)
		}
	}
}
func TestFullMatch(t *testing.T) {
	for _, s := range []string{`(?<version>1|1\.2)`, `(?i)(?P<version>1|1\.2)`, `(?=(?P<version>1\.2))1\.2`, `(?x)(?P<version>1\.2) # tag`} {
		r, err := Compile(s, "")
		if err != nil {
			t.Fatal(s, err)
		}
		v, rev, err := r.Include.Extract("1.2")
		if v != "1.2" || rev != "" || err != nil {
			t.Fatal(s, v, rev, err)
		}
		v, _, err = r.Include.Extract("x1.2")
		if v != "" || err != nil {
			t.Fatal(s, v, err)
		}
	}
}
