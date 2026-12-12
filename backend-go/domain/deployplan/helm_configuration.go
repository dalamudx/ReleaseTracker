package deployplan

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/legacyjson"
	"gopkg.in/yaml.v3"
)

// HelmConfiguration preserves private declarations; callers must never expose this projection as a public diff.
func HelmConfiguration(snapshot Object) (Object, error) {
	h, ok := snapshot["helm_configuration"].(Object)
	if !ok {
		return nil, ErrEvidence
	}
	schema, e := legacyjson.Compact(h["schema"])
	values, ok := h["values"].(Object)
	manifest, _ := h["manifest"].(string)
	if e != nil || schema != "1" || !ok || !helmJSON(values) || strings.TrimSpace(manifest) == "" {
		return nil, ErrEvidence
	}
	declarations, e := HelmDeclarations(manifest)
	if e != nil {
		return nil, e
	}
	projection := Object{"chart_name": snapshot["chart_name"], "chart_version": snapshot["chart_version"], "revision": snapshot["revision"], "helm_configuration": Object{"schema": 1, "values": values, "manifest": declarations}}
	// Normalize numeric representation without retaining aliases to caller-owned values.
	raw, e := json.Marshal(projection)
	if e != nil {
		return nil, ErrEvidence
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&projection) != nil {
		return nil, ErrEvidence
	}
	return projection, nil
}

// HelmDeclarations indexes validated resources from a private release manifest.
func HelmDeclarations(manifest string) (Object, error) {
	declarations := Object{}
	decoder := yaml.NewDecoder(strings.NewReader(manifest))
	for {
		var node yaml.Node
		if e := decoder.Decode(&node); e == io.EOF {
			break
		} else if e != nil {
			return nil, ErrEvidence
		}
		helmLegacyBooleans(&node)
		var value any
		if node.Decode(&value) != nil {
			return nil, ErrEvidence
		}
		if value == nil {
			continue
		}
		document, ok := value.(Object)
		if !ok {
			return nil, ErrEvidence
		}
		metadata, ok := document["metadata"].(Object)
		if !ok {
			return nil, ErrEvidence
		}
		api, aok := document["apiVersion"].(string)
		kind, kok := document["kind"].(string)
		name, nok := metadata["name"].(string)
		namespace := any("")
		if n, exists := metadata["namespace"]; exists {
			namespace = n
		}
		if _, ok := namespace.(string); !ok || !aok || !kok || !nok || api == "" || kind == "" || name == "" {
			return nil, ErrEvidence
		}
		identity, e := helmPublicJSON([]any{api, kind, namespace, name})
		if e != nil || declarations[identity] != nil {
			return nil, ErrEvidence
		}
		delete(document, "status")
		for _, key := range strings.Fields("uid resourceVersion generation creationTimestamp deletionTimestamp deletionGracePeriodSeconds managedFields selfLink") {
			delete(metadata, key)
		}
		if !helmJSON(document) {
			return nil, ErrEvidence
		}
		declarations[identity] = document
	}
	if len(declarations) == 0 {
		return nil, ErrEvidence
	}
	return declarations, nil
}

func helmJSON(v any) bool {
	switch v := v.(type) {
	case nil, string, bool, int, int64, uint64, float64, json.Number:
		return true
	case Object:
		for _, value := range v {
			if !helmJSON(value) {
				return false
			}
		}
		return true
	case []any:
		for _, value := range v {
			if !helmJSON(value) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func helmLegacyBooleans(n *yaml.Node) {
	// PyYAML's plain yes/no/on/off scalars are booleans; quoted strings remain strings.
	if n.Kind == yaml.ScalarNode && n.Tag == "!!str" && n.Style == 0 {
		switch n.Value {
		case "yes", "Yes", "YES", "on", "On", "ON":
			n.Tag, n.Value = "!!bool", "true"
		case "no", "No", "NO", "off", "Off", "OFF":
			n.Tag, n.Value = "!!bool", "false"
		}
	}
	for _, child := range n.Content {
		helmLegacyBooleans(child)
	}
}
