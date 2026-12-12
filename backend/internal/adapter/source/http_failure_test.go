package source

import (
	"net/http"
	"testing"
	"time"
)

func TestUpstreamRetryAfter(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, v := range []struct {
		s     int
		v     string
		secs  float64
		retry bool
	}{{503, "90", 90, true}, {429, "1.25", 1.25, true}, {500, now.Add(time.Hour).Format(http.TimeFormat), 3600, true}, {502, now.Add(-time.Minute).Format(http.TimeFormat), 0, true}, {401, "90", 0, false}, {408, "invalid", 0, true}, {504, "-6", 0, true}, {404, "", 0, false}} {
		f := httpFailure(&http.Response{StatusCode: v.s, Header: http.Header{"Retry-After": []string{v.v}}}, now)
		if f.Retryable() != v.retry || f.RetryAfter.Seconds() != v.secs {
			t.Fatal(v, f)
		}
	}
}
