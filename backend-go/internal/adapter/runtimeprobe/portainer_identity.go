package runtimeprobe

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/legacyjson"
	"io"
	"path"
	"slices"
	"strings"
)

// StackEngineIdentity identifies the authenticated engine route, not a container or proof of ownership. Podman compatibility /info IDs are deliberately never used.
func (p *Portainer) StackEngineIdentity(ctx context.Context, endpoint int64) (string, error) {
	if endpoint < 1 || p.endpointID != endpoint {
		return "", ErrStack
	}
	prefix := fmt.Sprintf("%s/%d", p.target, endpoint)
	get := func(s string) (recoveryObject, error) {
		b, e := p.get(ctx, prefix+s)
		if e != nil {
			return nil, e
		}
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		var out recoveryObject
		if d.Decode(&out) != nil || out == nil || d.Decode(new(any)) != io.EOF {
			return nil, ErrStack
		}
		return out, nil
	}
	info, e := get("/docker/info")
	if e != nil {
		return "", e
	}
	const podman = "podman-compat-v1:"
	_, buildah := info["BuildahVersion"]
	rootless, pod := info["Rootless"]
	if !buildah && !pod {
		id := text(info["ID"])
		if strings.TrimSpace(id) == "" || strings.HasPrefix(id, podman) {
			return "", ErrStack
		}
		return id, nil
	}
	version, e := get("/docker/version")
	if e != nil {
		return "", e
	}
	components, _ := version["Components"].([]any)
	identified := false
	for _, c := range components {
		if obj(c)["Name"] == "Podman Engine" {
			identified = true
			break
		}
	}
	if !identified {
		return "", ErrStack
	}
	route, e := get("")
	if e != nil {
		return "", e
	}
	id, iok := route["Id"].(json.Number)
	typ, tok := route["Type"].(json.Number)
	idNum, ie := id.Int64()
	typeNum, te := typ.Int64()
	root := text(info["DockerRootDir"])
	tls := obj(route["TLSConfig"])
	_, one := tls["TLS"].(bool)
	_, two := tls["TLSSkipVerify"].(bool)
	_, rok := rootless.(bool)
	edge, eok := route["EdgeID"].(string)
	if !iok || !tok || ie != nil || te != nil || idNum != endpoint || typeNum < 1 || !one || !two || !rok || route["EdgeID"] != nil && !eok || !strings.HasPrefix(root, "/") || root == "/" || slices.Contains(strings.Split(root, "/"), ".") || slices.Contains(strings.Split(root, "/"), "..") {
		return "", ErrStack
	}
	for _, v := range []any{root, route["URL"], info["Name"], info["Driver"], info["OSType"], info["Architecture"]} {
		s := text(v)
		if strings.TrimSpace(s) == "" || strings.IndexFunc(s, func(r rune) bool { return r < 32 }) >= 0 {
			return "", ErrStack
		}
	}
	clean := path.Clean(root)
	if strings.HasPrefix(root, "//") && !strings.HasPrefix(root, "///") {
		clean = "/" + clean
	}
	identity := recoveryObject{"portainer": strings.TrimSuffix(p.target, "/api/endpoints"), "endpoint": recoveryObject{"id": idNum, "type": typeNum, "url": route["URL"], "edge_id": edge, "tls": recoveryObject{"TLS": tls["TLS"], "TLSSkipVerify": tls["TLSSkipVerify"]}}, "host": info["Name"], "storage_root": clean, "storage_driver": info["Driver"], "rootless": rootless, "os": info["OSType"], "architecture": info["Architecture"]}
	raw, e := legacyjson.Compact(identity)
	if e != nil {
		return "", ErrStack
	}
	hash := sha256.Sum256([]byte(raw))
	return podman + hex.EncodeToString(hash[:]), nil
}
