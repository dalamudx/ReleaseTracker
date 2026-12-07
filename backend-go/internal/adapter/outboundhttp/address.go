// Package outboundhttp validates and pins destinations for outbound HTTP integrations.
package outboundhttp

import (
	"context"
	"errors"
	"net/netip"
	"regexp"
	"strings"
)

const FakeIPSetting = "system.webhook_fake_ip_cidrs"

var (
	ErrDestination = errors.New("outbound destination not allowed")
	ErrDNS         = errors.New("outbound DNS resolution failed")
	qualifiedHost  = regexp.MustCompile(`^(?:[a-z0-9-]+\.)+[a-z][a-z0-9-]*$`)
	protected      = prefixes(`0.0.0.0/8 127.0.0.0/8 169.254.0.0/16 224.0.0.0/4 240.0.0.0/4 ::/96 ::ffff:0:0/96 64:ff9b::/96 64:ff9b:1::/48 2002::/16 fe80::/10 ff00::/8 169.254.169.254/32 169.254.170.2/32 100.100.100.200/32 168.63.129.16/32 fd00:ec2::254/128`)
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
	return !contains(protected, a) && (a.Is4() || globalV6.Contains(a)) && (!contains(special, a) || contains(exceptions, a))
}

func fakeRanges(raw string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		p, err := netip.ParsePrefix(line)
		if err != nil || p != p.Masked() {
			return nil, ErrDestination
		}
		for _, block := range protected {
			if block.Overlaps(p) {
				return nil, ErrDestination
			}
		}
		out = append(out, p)
	}
	return out, nil
}

// pinAddress validates every answer before selecting the first, as the released client does.
// host is the lowercased ASCII name used for DNS, Host and certificate validation.
func pinAddress(ctx context.Context, scheme, host string, port int, verify bool, setting func(context.Context, string) (string, error), lookup func(context.Context, string, string) ([]netip.Addr, error)) (netip.Addr, error) {
	var zero netip.Addr
	if !(scheme == "http" && (port == 80 || port == 8080) || scheme == "https" && (port == 443 || port == 8443 || port == 9443)) || host == "" || strings.ContainsAny(host, "%/@?#\r\n\x00") {
		return zero, ErrDestination
	}
	switch host {
	case "metadata", "metadata.google.internal", "metadata.azure.internal", "instance-data.ec2.internal":
		return zero, ErrDestination
	}
	var allowed []netip.Prefix
	var err error
	addr, literalErr := netip.ParseAddr(host)
	if literalErr != nil && scheme == "https" && verify && setting != nil && qualifiedHost.MatchString(host) {
		raw, e := setting(ctx, FakeIPSetting)
		if e != nil {
			return zero, ErrDestination
		}
		allowed, err = fakeRanges(raw)
		if err != nil {
			return zero, err
		}
	}
	answers := []netip.Addr{addr}
	if literalErr != nil {
		answers, err = lookup(ctx, "ip", host)
		if e := ctx.Err(); e != nil {
			return zero, e
		}
		if err != nil || len(answers) == 0 {
			return zero, ErrDNS
		}
	}
	for _, a := range answers {
		if !a.IsValid() || a.Zone() != "" || !public(a) && !contains(allowed, a) {
			return zero, ErrDestination
		}
	}
	return answers[0], nil
}
