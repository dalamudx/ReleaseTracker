package outboundhttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"testing"
)

func TestPinEveryAnswerAndRereadPolicy(t *testing.T) {
	ctx := t.Context()
	raw := "198.18.0.0/24"
	calls := 0
	setting := func(context.Context, string) (string, error) { calls++; return raw, nil }
	answers := []netip.Addr{netip.MustParseAddr("198.18.0.3")}
	lookup := func(context.Context, string, string) ([]netip.Addr, error) { return answers, nil }
	pin := func() (netip.Addr, error) {
		return pinAddress(ctx, "https", "service.example", 443, true, setting, lookup)
	}
	ip, e := pin()
	if e != nil || ip != answers[0] {
		t.Fatal(ip, e)
	}
	answers = append(answers, netip.MustParseAddr("127.0.0.1"))
	if _, e = pin(); !errors.Is(e, ErrDestination) {
		t.Fatal(e)
	}
	answers = answers[:1]
	raw = ""
	if _, e = pin(); !errors.Is(e, ErrDestination) || calls != 3 {
		t.Fatal(calls, e)
	}
	for _, raw := range []string{"0.0.0.0/0", "::/0", "168.63.129.0/24", "::ffff:0:0/96", "198.18.0.2/24"} {
		if _, e := fakeRanges(raw); e == nil {
			t.Fatal(raw)
		}
	}
}

func TestReleasedAddressPolicy(t *testing.T) {
	path := os.Getenv("RT_HTTP_POLICY")
	if path == "" {
		t.Skip("requires released outbound oracle")
	}
	data, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	var cases []struct {
		Host, Scheme, Policy string
		Port                 int
		Verify, OK           bool
		Answers              []string
		Reads                int
	}
	if e = json.Unmarshal(data, &cases); e != nil || len(cases) < 40 {
		t.Fatal(e, len(cases))
	}
	t.Logf("%d released destination decisions", len(cases))
	for _, c := range cases {
		reads := 0
		ip, e := pinAddress(t.Context(), c.Scheme, c.Host, c.Port, c.Verify, func(context.Context, string) (string, error) { reads++; return c.Policy, nil }, func(context.Context, string, string) ([]netip.Addr, error) {
			var out []netip.Addr
			for _, s := range c.Answers {
				out = append(out, netip.MustParseAddr(s))
			}
			return out, nil
		})
		if (e == nil) != c.OK || reads != c.Reads || e == nil && ip != netip.MustParseAddr(c.Answers[0]) {
			t.Errorf("%+v got %v, %v, %d reads", c, ip, e, reads)
		}
	}
}
