package runtimeprobe

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"gopkg.in/yaml.v3"
)

// WorkloadImages projects configured images, without applying deployment admission rules.
func (k *Kubernetes) WorkloadImages(ctx context.Context, ref WorkloadRef) (map[string]string, error) {
	path, err := k.workloadPath(ref)
	if err != nil {
		return nil, err
	}
	var raw workloadDocument
	if err := k.getJSON(ctx, path, &raw); err != nil {
		return nil, err
	}
	images := map[string]string{}
	for _, container := range raw.Spec.Template.Spec.Containers {
		if strings.TrimSpace(container.Name) != "" && strings.TrimSpace(container.Image) != "" {
			images[container.Name] = container.Image
		}
	}
	return images, nil
}

// StackImages reads declarations only. It neither resolves environment variables nor inspects running containers.
func (p *Portainer) StackImages(ctx context.Context, ref StackRef) (map[string]*string, error) {
	if ref.Endpoint <= 0 || ref.ID <= 0 {
		return nil, ErrStack
	}
	base := strings.TrimSuffix(p.target, "/endpoints") + fmt.Sprintf("/stacks/%d", ref.ID)
	query := fmt.Sprintf("?endpointId=%d", ref.Endpoint)
	b, err := p.get(ctx, base+query)
	if err != nil {
		return nil, err
	}
	var detail map[string]any
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.UseNumber()
	if decoder.Decode(&detail) != nil || detail == nil || decoder.Decode(new(any)) != io.EOF {
		return nil, ErrResponse
	}
	kind := detail["Type"]
	if kind == nil {
		kind = detail["type"]
	}
	typ := portainerText(kind, true)
	if typ == nil || (strings.ToLower(*typ) != "standalone" && *typ != "2") {
		return nil, ErrStack
	}
	git, ok := detail["GitConfig"].(map[string]any)
	if !ok {
		git = obj(detail["gitConfig"])
	}
	if portainerText(portainerOr(git["URL"], git["url"]), false) != nil {
		return nil, ErrStack
	}
	raw, err := p.stackDisplayFile(ctx, base+"/file"+query)
	if err != nil {
		return nil, err
	}
	return stackDisplayImages(raw), nil
}

func (p *Portainer) stackDisplayFile(ctx context.Context, path string) (string, error) {
	b, err := p.get(ctx, path)
	if err != nil {
		return "", err
	}
	var file map[string]any
	if json.Unmarshal(b, &file) != nil {
		return "", ErrResponse
	}
	var content any
	for _, key := range []string{"StackFileContent", "stackFileContent", "FileContent", "fileContent"} {
		content = portainerOr(content, file[key])
	}
	raw := portainerText(content, false)
	if raw == nil {
		return "", ErrResponse
	}
	return *raw, nil
}

func stackDisplayImages(raw string) map[string]*string {
	images := map[string]*string{}
	for _, row := range stackDisplayServices(raw) {
		images[row.Service] = row.Image
	}
	return images
}

type stackServiceDisplay struct {
	Service string  `json:"service"`
	Image   *string `json:"image"`
}

func stackDisplayServices(raw string) []stackServiceDisplay {
	images := []stackServiceDisplay{}
	decoder := yaml.NewDecoder(strings.NewReader(raw))
	var node yaml.Node
	if decoder.Decode(&node) != nil || decoder.Decode(new(any)) != io.EOF {
		return images
	}
	stackDisplayYAML(&node)
	var doc struct {
		Services yaml.Node `yaml:"services"`
	}
	if node.Decode(&doc) != nil {
		return images
	}
	var services map[any]any
	if doc.Services.Decode(&services) != nil {
		return images
	}
	for _, service := range stackDisplayKeys(&doc.Services, map[*yaml.Node]bool{}) {
		name := strings.TrimSpace(service)
		if name == "" {
			continue
		}
		var image any
		switch config := services[service].(type) {
		case map[string]any:
			image = config["image"]
		case map[any]any:
			image = config["image"]
		}
		images = append(images, stackServiceDisplay{name, portainerText(image, false)})
	}
	return images
}

// PyYAML keeps the first key position and the last value, and resolves plain on/off/yes/no as booleans.
func stackDisplayYAML(n *yaml.Node) {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!str" && n.Style == 0 {
		switch n.Value {
		case "yes", "Yes", "YES", "on", "On", "ON":
			n.Tag, n.Value = "!!bool", "true"
		case "no", "No", "NO", "off", "Off", "OFF":
			n.Tag, n.Value = "!!bool", "false"
		}
	}
	for _, child := range n.Content {
		stackDisplayYAML(child)
	}
	if n.Kind != yaml.MappingNode {
		return
	}
	positions := map[string]int{}
	var content []*yaml.Node
	for i := 0; i < len(n.Content); i += 2 {
		key := n.Content[i]
		if key.Kind == yaml.ScalarNode {
			id := key.Tag + "\x00" + key.Value
			if pos, ok := positions[id]; ok {
				content[pos+1] = n.Content[i+1]
				continue
			}
			positions[id] = len(content)
		}
		content = append(content, key, n.Content[i+1])
	}
	n.Content = content
}

// Preserve declaration order when distinct keys normalize to the same display name.
func stackDisplayKeys(n *yaml.Node, seen map[*yaml.Node]bool) []string {
	if n == nil || seen[n] {
		return nil
	}
	seen[n] = true
	if n.Kind == yaml.AliasNode {
		return stackDisplayKeys(n.Alias, seen)
	}
	var keys []string
	if n.Kind == yaml.SequenceNode {
		for i := len(n.Content) - 1; i >= 0; i-- {
			keys = append(keys, stackDisplayKeys(n.Content[i], seen)...)
		}
		return keys
	}
	if n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i < len(n.Content); i += 2 {
		if n.Content[i].Tag == "!!merge" {
			keys = append(keys, stackDisplayKeys(n.Content[i+1], seen)...)
		}
	}
	for i := 0; i < len(n.Content); i += 2 {
		key := n.Content[i]
		if key.Kind == yaml.ScalarNode && key.Tag == "!!str" {
			keys = append(keys, key.Value)
		}
	}
	unique := keys[:0]
	names := map[string]bool{}
	for _, key := range keys {
		if !names[key] {
			names[key] = true
			unique = append(unique, key)
		}
	}
	return unique
}
