package runtimeprobe

import (
	"bytes"
	"context"
	"encoding/json"
	"net/netip"
	"strconv"
	"strings"
)

func healthySubmitted(c, submitted map[string]any) bool {
	image := strings.TrimPrefix(text(submitted["image_id"]), "sha256:")
	cfg, state := obj(c["Config"]), obj(c["State"])
	if !nativeContainerID.MatchString(image) || strings.TrimPrefix(text(c["Image"]), "sha256:") != image || text(submitted["image"]) == "" || cfg["Image"] != submitted["image"] || state["Running"] != true || state["Dead"] == true {
		return false
	}
	health := obj(state["Health"])
	if health == nil {
		health = obj(state["Healthcheck"])
	}
	if health != nil {
		return health["Status"] == "healthy"
	}
	check, _ := obj(cfg["Healthcheck"])["Test"].([]any)
	before, ok := submitted["restart_count"].(json.Number)
	now, valid := c["RestartCount"].(json.Number)
	return (len(check) == 0 || check[0] == "NONE") && ok && valid && now == before
}
func (e *Engine) submittedContainer(ctx context.Context, ref, row map[string]any) (map[string]any, error) {
	c, _, err := e.readSubmittedContainer(ctx, ref, row)
	return c, err
}

func (e *Engine) readSubmittedContainer(ctx context.Context, ref, row map[string]any) (map[string]any, json.RawMessage, error) {
	id := text(row["id"])
	name := strings.TrimPrefix(text(ref["container_name"]), "/")
	if !nativeContainerID.MatchString(id) || ref["mode"] != "container" || name == "" && ref["container_id"] != id {
		return nil, nil, ErrResponse
	}
	raw, err := e.inspectContainerRaw(ctx, map[string]any{"mode": "container", "container_id": id})
	if err != nil {
		return nil, nil, err
	}
	c, err := decodeContainer(raw)
	if err != nil || c["Id"] != id || !healthySubmitted(c, row) || name != "" && strings.TrimPrefix(text(c["Name"]), "/") != name {
		return nil, nil, ErrResponse
	}
	return c, raw, nil
}

// SubmittedEndpoint resolves the probe from the same inspect reply as the checked container and image.
func (e *Engine) SubmittedEndpoint(ctx context.Context, ref, row map[string]any, engineHost string, port int) (string, int, error) {
	_, raw, err := e.readSubmittedContainer(ctx, ref, row)
	if err != nil {
		return "", 0, err
	}
	var c struct{ NetworkSettings json.RawMessage }
	if json.Unmarshal(raw, &c) != nil {
		return "", 0, ErrResponse
	}
	h, p := derivedEndpoint(c.NetworkSettings, engineHost, port)
	return h, p, nil
}

func derivedEndpoint(raw json.RawMessage, engineHost string, port int) (string, int) {
	var network struct {
		IPAddress string
		Networks  json.RawMessage
		Ports     map[string][]struct{ HostPort json.Number }
	}
	if json.Unmarshal(raw, &network) != nil {
		return "", 0
	}
	host := ""
	// The released adapter chooses the first address in inspect order, not lexical network-name order.
	if len(network.Networks) > 0 && string(network.Networks) != "null" {
		d := json.NewDecoder(bytes.NewReader(network.Networks))
		tok, err := d.Token()
		if err != nil || tok != json.Delim('{') {
			return "", 0
		}
		for d.More() {
			if _, err = d.Token(); err != nil {
				return "", 0
			}
			var n struct{ IPAddress string }
			if d.Decode(&n) != nil {
				return "", 0
			}
			if host = strings.TrimSpace(n.IPAddress); host != "" {
				break
			}
		}
	}
	if host == "" {
		host = strings.TrimSpace(network.IPAddress)
	}
	if host != "" {
		ip, err := netip.ParseAddr(host)
		if err != nil || ip.Zone() != "" || ip.IsUnspecified() || ip.IsMulticast() {
			return "", 0
		}
		return ip.String(), port
	}
	for _, binding := range network.Ports[strconv.Itoa(port)+"/tcp"] {
		if p, err := strconv.ParseUint(string(binding.HostPort), 10, 16); err == nil && p != 0 {
			return engineHost, int(p)
		}
	}
	return "", 0
}
