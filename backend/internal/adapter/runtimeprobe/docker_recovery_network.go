package runtimeprobe

import "net/netip"

// Only replay explicitly assigned addresses that the saved endpoint actually used.
func dockerStaticAddresses(endpoint map[string]any) (map[string]any, error) {
	config, ok := endpoint["IPAMConfig"].(map[string]any)
	if !ok && endpoint["IPAMConfig"] != nil {
		return nil, ErrResponse
	}
	addresses := map[string]any{}
	for key, value := range config {
		field := "IPAddress"
		switch key {
		case "IPv4Address":
		case "IPv6Address":
			field = "GlobalIPv6Address"
		case "LinkLocalIPs":
			if value == nil {
				continue
			}
			if ips, ok := value.([]any); ok && len(ips) == 0 {
				continue
			}
			return nil, ErrResponse
		default:
			return nil, ErrResponse
		}
		if value == nil || value == "" {
			continue
		}
		ip, err := netip.ParseAddr(text(value))
		observed, err2 := netip.ParseAddr(text(endpoint[field]))
		if err != nil || err2 != nil || !ip.IsGlobalUnicast() || ip.Zone() != "" || ip.Is4In6() || ip.Is4() != (key == "IPv4Address") || ip != observed {
			return nil, ErrResponse
		}
		addresses[key] = value
	}
	return addresses, nil
}

type dockerRecoveryNetwork struct {
	ID, Name, Driver, Scope string
	IPAM                    struct{ Driver string }
	Containers              map[string]struct{ IPv4Address, IPv6Address string }
}

func (n dockerRecoveryNetwork) checkAvailable(addresses map[string]any, current string) error {
	if len(addresses) == 0 {
		return nil
	}
	if n.Scope != "local" || n.Driver != "bridge" || n.IPAM.Driver != "default" || n.Containers == nil || !nativeContainerID.MatchString(current) {
		return ErrResponse
	}
	for key, raw := range addresses {
		want, err := netip.ParseAddr(text(raw))
		if err != nil {
			return ErrResponse
		}
		for id, member := range n.Containers {
			address := member.IPv4Address
			if key == "IPv6Address" {
				address = member.IPv6Address
			}
			if address == "" {
				continue
			}
			p, err := netip.ParsePrefix(address)
			if err != nil || p.Addr() == want && id != current {
				return ErrResponse
			}
		}
	}
	return nil
}
