package readiness

import "testing"

func TestManualHTTPBodyDecoding(t *testing.T) {
	for _, r := range []struct {
		pattern string
		body    string
		match   bool
	}{
		{`^��$`, "\xff\xff", true}, {`^�$`, "\xe2\x82", true}, {`^�$`, "\xff\xff", false}, {`^\�$`, "�", true}, {`^\\�$`, "\\�", true}, {`(?<=ok:)\d+`, "ok:42", true},
	} {
		c, ok := ManualHTTP(Object{"host": "test.invalid", "path": "/", "expected_body_regex": r.pattern})
		if !ok || c.MatchesBody([]byte(r.body)) != r.match {
			t.Errorf("pattern %q failed", r.pattern)
		}
	}
}
