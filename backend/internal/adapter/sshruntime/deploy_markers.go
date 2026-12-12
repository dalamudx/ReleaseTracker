package sshruntime

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Add enrollment labels only to the write plan. Admission and no-change checks use the unmarked plan.
func (s preparedSource) markDeployment(markers map[string]string) (LiteralImagePlan, map[string]any, error) {
	var bad LiteralImagePlan
	if len(markers) != 4 || markers["releasetracker.io/managed-by"] == "" || markers["releasetracker.io/target-id"] == "" || markers["releasetracker.io/schema"] != "1" || markers["releasetracker.io/deployment-id"] == "" {
		return bad, nil, errImagePlan
	}
	p, plan := s.project, s.plan
	if p.Strategy == "override" {
		return p.overridePreview(s.inputs.files, s.rendered, s.targets, markers)
	}
	// Never split a source file and an environment file across two remote commits.
	if len(p.Config) == 0 || plan.file != projectPaths(p.Dir, p.Config)[len(p.Config)-1] {
		return bad, nil, errImagePlan
	}
	var doc yaml.Node
	var expected map[string]any
	decoder := json.NewDecoder(bytes.NewReader(plan.expected))
	decoder.UseNumber()
	if decoder.Decode(&expected) != nil || yaml.Unmarshal([]byte(plan.staged), &doc) != nil || len(doc.Content) != 1 {
		return bad, nil, errImagePlan
	}
	services := child(doc.Content[0], "services")
	rendered, _ := expected["services"].(map[string]any)
	for name := range s.targets {
		row := child(services, name)
		actual, _ := rendered[name].(map[string]any)
		if row == nil || row.Kind != yaml.MappingNode || actual == nil {
			return bad, nil, errImagePlan
		}
		labels := child(row, "labels")
		if labels == nil {
			labels = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			row.Content = append(row.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "labels"}, labels)
		}
		if labels.Kind != yaml.SequenceNode && labels.Kind != yaml.MappingNode {
			return bad, nil, errImagePlan
		}
		values, ok := actual["labels"].(map[string]any)
		if !ok {
			if actual["labels"] != nil {
				return bad, nil, errImagePlan
			}
			values = map[string]any{}
			actual["labels"] = values
		}
		for _, key := range slices.Sorted(maps.Keys(markers)) {
			value := markers[key]
			values[key] = value
			n := child(labels, key)
			if labels.Kind == yaml.SequenceNode {
				for _, item := range labels.Content {
					if k, _, _ := strings.Cut(item.Value, "="); k == key {
						if n != nil {
							return bad, nil, errImagePlan
						}
						n = item
					}
				}
				value = key + "=" + value
			} else if n == nil {
				labels.Content = append(labels.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key})
			}
			if n == nil {
				n = &yaml.Node{Kind: yaml.ScalarNode}
				labels.Content = append(labels.Content, n)
			}
			if n.Kind != yaml.ScalarNode {
				return bad, nil, errImagePlan
			}
			n.Tag, n.Value = "!!str", value
		}
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if enc.Encode(&doc) != nil || enc.Close() != nil || buf.Len() > 1<<20 {
		return bad, nil, errImagePlan
	}
	plan.staged = buf.String()
	var err error
	plan.expected, err = json.Marshal(expected)
	if err != nil {
		return bad, nil, errImagePlan
	}
	hashes := map[string]any{}
	for file, v := range s.inputs.files {
		hashes[file] = nil
		if v != nil {
			hashes[file] = fileHash(*v)
		}
	}
	return p.publicImagePlan(s.inputs.files, s.rendered, s.targets, hashes, plan)
}
