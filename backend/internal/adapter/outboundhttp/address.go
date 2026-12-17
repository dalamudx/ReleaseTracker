// Package outboundhttp validates and pins destinations for outbound HTTP integrations.
package outboundhttp

import (
	"context"
	"errors"
	"net/netip"
	"regexp"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/policy"
)

const FakeIPSetting = policy.FakeIPSettingKey

var (
	ErrDestination = errors.New("outbound destination not allowed")
	ErrDNS         = errors.New("outbound DNS resolution failed")
	qualifiedHost  = regexp.MustCompile(`^(?:[a-z0-9-]+\.)+[a-z][a-z0-9-]*$`)
	special        = prefixes(`10.0.0.0/8 100.64.0.0/10 172.16.0.0/12 192.0.0.0/24 192.0.2.0/24 192.168.0.0/16 198.18.0.0/15 198.51.100.0/24 203.0.113.0/24 2001::/23 2001:db8::/32 3fff::/20`)
	exceptions     = prefixes(`192.0.0.9/32 192.0.0.10/32 2001:1::1/128 2001:1::2/128 2001:3::/32 2001:4:112::/48 2001:20::/28 2001:30::/28`)
	globalV6       = netip.MustParsePrefix("2000::/3")
)

func prefixes(list string) []netip.Prefix {
	var out []netip.Prefix
	for _, s := range strings.Fields(list) {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}
func contains(list []netip.Prefix, a netip.Addr) bool {
	for _, p := range list {
		if p.Contains(a) {
			return true
		}
	}
	return false
}
func public(a netip.Addr) bool {
	a = a.Unmap()
	return !policy.IsProtectedDestination(a) && (a.Is4() || globalV6.Contains(a)) && (!contains(special, a) || contains(exceptions, a))
}

func fakeRanges(raw string) ([]netip.Prefix, error) {
	ranges, err := policy.ParseFakeIPCIDRs(raw)
	if err != nil {
		return nil, ErrDestination
	}
	return ranges, nil
}

// pinAddress validates every answer before selecting the first, as the released client does.
// host is the lowercased ASCII name used for DNS, Host and certificate validation.
func pinAddress(ctx context.Context, scheme, host string, port int, verify bool, setting func(context.Context, string) (string, error), lookup func(context.Context, string, string) ([]netip.Addr, error)) (netip.Addr, error) {
	if !(scheme == "http" && (port == 80 || port == 8080) || scheme == "https" && (port == 443 || port == 8443 || port == 9443)) {
		return netip.Addr{}, ErrDestination
	}
	answers, err := resolveAddresses(ctx, scheme, host, verify, setting, lookup)
	if err != nil {
		return netip.Addr{}, err
	}
	return answers[0], nil
}

func resolveAddresses(ctx context.Context, scheme, host string, verify bool, setting func(context.Context, string) (string, error), lookup func(context.Context, string, string) ([]netip.Addr, error)) ([]netip.Addr, error) {
	if host == "" || strings.ContainsAny(host, "%/@?#\r\n\x00") {
		return nil, ErrDestination
	}
	switch host {
	case "metadata", "metadata.google.internal", "metadata.azure.internal", "instance-data.ec2.internal":
		return nil, ErrDestination
	}
	var allowed []netip.Prefix
	var err error
	addr, literalErr := netip.ParseAddr(host)
	if literalErr != nil && scheme == "https" && verify && setting != nil && qualifiedHost.MatchString(host) {
		raw, e := setting(ctx, FakeIPSetting)
		if e != nil {
			return nil, ErrDestination
		}
		allowed, err = fakeRanges(raw)
		if err != nil {
			return nil, err
		}
	}
	answers := []netip.Addr{addr}
	if literalErr != nil {
		answers, err = lookup(ctx, "ip", host)
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if err != nil || len(answers) == 0 {
			return nil, ErrDNS
		}
	}
	for _, a := range answers {
		if !a.IsValid() || a.Zone() != "" || !public(a) && !contains(allowed, a) {
			return nil, ErrDestination
		}
	}
	return answers, nil
}
