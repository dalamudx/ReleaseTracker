package sshruntime

import (
	"bytes"
	"encoding/json"
	"gopkg.in/yaml.v3"
	"maps"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

func (p ComposeProject) overridePath() string {
	return path.Join(p.Dir, ".releasetracker-"+p.Project+".override.yml")
}

// Only the image and the released enrollment labels belong in the managed override.
func ownedOverride(raw string) (map[string]any, error) {
	sv, e := sourceServices(raw)
	if e != nil {
		return nil, e
	}
	var root map[string]any
	if yaml.Unmarshal([]byte(raw), &root) != nil || len(root) != 1 {
		return nil, errImagePlan
	}
	for i := 0; i < len(sv.Content); i += 2 {
		name, row := sv.Content[i].Value, sv.Content[i+1]
		if !serviceName.MatchString(name) || row.Kind != yaml.MappingNode || child(row, "image") == nil {
			return nil, errImagePlan
		}
		for j := 0; j < len(row.Content); j += 2 {
			key, v := row.Content[j].Value, row.Content[j+1]
			switch key {
			case "image":
				if v.ShortTag() != "!!str" || !validImage(v.Value) {
					return nil, errImagePlan
				}
			case "labels":
				if v.Kind != yaml.MappingNode {
					return nil, errImagePlan
				}
				for k := 0; k < len(v.Content); k += 2 {
					switch v.Content[k].Value {
					case "releasetracker.io/managed-by", "releasetracker.io/target-id", "releasetracker.io/schema", "releasetracker.io/deployment-id":
					default:
						return nil, errImagePlan
					}
					if v.Content[k+1].ShortTag() != "!!str" {
						return nil, errImagePlan
					}
				}
			default:
				return nil, errImagePlan
			}
		}
	}
	v, ok := root["services"].(map[string]any)
	if !ok {
		return nil, errImagePlan
	}
	return v, nil
}

// Match sorted Python mapping order rather than yaml.v3's numeric-aware map ordering.
func overrideNode(v any) (*yaml.Node, error) {
	if row, ok := v.(map[string]any); ok {
		n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		for _, key := range slices.Sorted(maps.Keys(row)) {
			k, e := overrideNode(key)
			if e != nil {
				return nil, e
			}
			value, e := overrideNode(row[key])
			if e != nil {
				return nil, e
			}
			n.Content = append(n.Content, k, value)
		}
		return n, nil
	}
	s, ok := v.(string)
	if !ok {
		return nil, errImagePlan
	}
	n := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}
	var implicit yaml.Node
	if yaml.Unmarshal([]byte(s), &implicit) != nil || len(implicit.Content) != 1 || implicit.Content[0].ShortTag() != "!!str" {
		n.Style = yaml.SingleQuotedStyle
	}
	switch strings.ToLower(s) {
	case "yes", "no", "on", "off":
		n.Style = yaml.SingleQuotedStyle
	}
	return n, nil
}
func (p ComposeProject) overridePreview(inputs map[string]*string, rendered map[string]any, targets, markers map[string]string) (LiteralImagePlan, map[string]any, error) {
	var bad LiteralImagePlan
	if _, e := p.ProjectArgs(false); e != nil || len(targets) == 0 || len(targets) > 64 {
		return bad, nil, errImagePlan
	}
	env := p.Env
	if len(env) == 0 {
		if path.Dir(projectPaths(p.Dir, p.Config)[0]) != path.Clean(p.Dir) {
			return bad, nil, errImagePlan
		}
		env = []string{".env"}
	}
	dest := p.overridePath()
	names := append(projectPaths(p.Dir, p.Config), projectPaths(p.Dir, env)...)
	names = append(names, dest)
	if len(inputs) != len(names) {
		return bad, nil, errImagePlan
	}
	hashes := map[string]any{}
	for i, f := range names {
		s, ok := inputs[f]
		if !ok || s == nil && (i < len(p.Config) || len(p.Env) > 0 && f != dest) {
			return bad, nil, errImagePlan
		}
		if s == nil {
			hashes[f] = nil
			continue
		}
		if len(*s) > 1<<20 || !utf8.ValidString(*s) {
			return bad, nil, errImagePlan
		}
		hashes[f] = fileHash(*s)
		if i < len(p.Config) {
			if _, e := sourceServices(*s); e != nil {
				return bad, nil, e
			}
		}
	}
	owned := map[string]any{}
	if prior := inputs[dest]; prior != nil {
		var e error
		owned, e = ownedOverride(*prior)
		if e != nil {
			return bad, nil, e
		}
	}
	actual, _ := rendered["services"].(map[string]any)
	services := maps.Clone(actual)
	for name, img := range targets {
		svc, _ := actual[name].(map[string]any)
		old, _ := svc["image"].(string)
		if !serviceName.MatchString(name) || !validImage(old) || !validImage(img) {
			return bad, nil, errImagePlan
		}
		s := maps.Clone(svc)
		s["image"] = img
		services[name] = s
		v, _ := owned[name].(map[string]any)
		if v == nil {
			v = map[string]any{}
			owned[name] = v
		}
		v["image"] = img
		if len(markers) > 0 {
			labels, ok := svc["labels"].(map[string]any)
			if !ok && svc["labels"] != nil {
				return bad, nil, errImagePlan
			}
			merged, managed := map[string]any{}, map[string]any{}
			maps.Copy(merged, labels)
			for k, value := range markers {
				merged[k], managed[k] = value, value
			}
			s["labels"], v["labels"] = merged, managed
		}
	}
	expected := maps.Clone(rendered)
	expected["services"] = services
	wire, e := json.Marshal(expected)
	if e != nil {
		return bad, nil, e
	}
	node, e := overrideNode(map[string]any{"services": owned})
	if e != nil {
		return bad, nil, e
	}
	var b bytes.Buffer
	b.WriteString("# Managed by ReleaseTracker; include this file last when running Compose manually.\n")
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if e = enc.Encode(node); e != nil || enc.Close() != nil || b.Len() > 1<<20 {
		return bad, nil, errImagePlan
	}
	return p.publicImagePlan(inputs, rendered, targets, hashes, LiteralImagePlan{staged: b.String(), expected: wire, file: dest})
}
