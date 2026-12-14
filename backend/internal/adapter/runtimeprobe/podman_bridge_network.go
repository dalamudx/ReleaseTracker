package runtimeprobe

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"net/url"
	"reflect"
	"slices"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
)

type podmanBridgeNetwork struct {
	ID, Name, Driver string
	IPAM             struct{ Driver string } `json:"ipam_options"`
	Subnets          []struct{ Subnet, Gateway string }
	Containers       map[string]struct {
		Interfaces map[string]struct {
			MAC     string `json:"mac_address"`
			Subnets []struct{ IPNet string }
		}
	}
}

// Only the current member may release an address for this replacement.
func (n podmanBridgeNetwork) options(ep recoveryObject, current string) (recoveryObject, error) {
	policy := text(ep["address_policy"])
	out := recoveryObject{}
	if ep["aliases"] != nil {
		out["aliases"] = ep["aliases"]
	}
	if !nativeContainerID.MatchString(current) || len(n.Containers[current].Interfaces) != 1 {
		return nil, ErrWorkloadChanged
	}
	for name := range n.Containers[current].Interfaces {
		if name == "" {
			return nil, ErrResponse
		}
		out["interface_name"] = name
	}
	if policy == "dynamic" {
		return out, nil
	}
	if n.IPAM.Driver != "host-local" {
		return nil, ErrResponse
	}
	var ips []netip.Addr
	for _, family := range []string{"4", "6"} {
		value := text(ep["ipv"+family+"_address"])
		if value == "" && !strings.Contains(policy, family) {
			continue
		}
		ip, err := netip.ParseAddr(value)
		if err != nil || !ip.IsGlobalUnicast() || ip.Is4In6() || ip.Zone() != "" || ip.Is4() != (family == "4") {
			return nil, ErrResponse
		}
		valid := false
		for _, subnet := range n.Subnets {
			prefix, err := netip.ParsePrefix(subnet.Subnet)
			gateway, parseErr := netip.ParseAddr(subnet.Gateway)
			if err != nil || subnet.Gateway != "" && (parseErr != nil || gateway == ip) {
				return nil, ErrResponse
			}
			valid = valid || prefix.Contains(ip)
		}
		if !valid {
			return nil, ErrWorkloadChanged
		}
		ips = append(ips, ip)
	}
	if len(ips) != 0 {
		out["static_ips"] = ips
	} else if policy != "mac" {
		return nil, ErrResponse
	}
	mac := text(ep["mac_address"])
	if mac != "" || policy == "observed" || strings.Contains(policy, "mac") {
		addr, err := net.ParseMAC(mac)
		if err != nil || len(addr) != 6 || addr[0]&1 != 0 || slices.Equal(addr, make([]byte, 6)) {
			return nil, ErrResponse
		}
		mac = addr.String()
		out["static_mac"] = mac
	}
	for id, member := range n.Containers {
		if id == current {
			continue
		}
		if len(member.Interfaces) == 0 {
			return nil, ErrResponse
		}
		for _, iface := range member.Interfaces {
			if len(ips) > 0 && len(iface.Subnets) == 0 {
				return nil, ErrResponse
			}
			if mac != "" {
				other, err := net.ParseMAC(iface.MAC)
				if err != nil || len(other) != 6 || other.String() == mac {
					return nil, ErrWorkloadChanged
				}
			}
			for _, subnet := range iface.Subnets {
				p, err := netip.ParsePrefix(subnet.IPNet)
				if err != nil || slices.Contains(ips, p.Addr()) {
					return nil, ErrWorkloadChanged
				}
			}
		}
	}
	return out, nil
}

func (e *Engine) podmanBridges(ctx context.Context, current, snap, endpoints recoveryObject) (recoveryObject, error) {
	if len(endpoints) == 0 || len(endpoints) != len(obj(obj(current["network_config"])["endpoints"])) {
		return nil, ErrWorkloadChanged
	}
	nets, policies := recoveryObject{}, recoveryObject{}
	for name, raw := range endpoints {
		id := podmanBridgeID(snap, name)
		if id == "" || id != podmanBridgeID(current, name) {
			return nil, ErrWorkloadChanged
		}
		var network podmanBridgeNetwork
		if err := e.getJSON(ctx, strings.TrimSuffix(e.target, "/version")+"/networks/"+url.PathEscape(name)+"/json", &network); err != nil {
			return nil, err
		}
		if network.ID != id || network.Name != name || network.Driver != "bridge" {
			return nil, ErrWorkloadChanged
		}
		opts, err := network.options(obj(raw), text(current["container_id"]))
		if err != nil {
			return nil, err
		}
		nets[name], policies[name] = opts, obj(raw)["address_policy"]
	}
	marker, err := json.Marshal(policies)
	if err != nil {
		return nil, err
	}
	return recoveryObject{"networks": nets, "containerCreateCommand": []string{"ReleaseTracker", "bridge", string(marker)}}, nil
}

func (e *Engine) checkPodmanBridges(ctx context.Context, current, snap, body recoveryObject) error {
	if body["networks"] == nil {
		return nil
	}
	projected, err := recovery.ProjectEngineContainer(snap)
	if err != nil {
		return err
	}
	fresh, err := e.podmanBridges(ctx, current, snap, obj(obj(projected["networks"])["endpoints"]))
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(fresh["networks"], body["networks"]) {
		return ErrWorkloadChanged
	}
	return nil
}
