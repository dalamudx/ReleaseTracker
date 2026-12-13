package sshruntime

import (
	"bytes"
	"encoding/json"
	"errors"
	"gopkg.in/yaml.v3"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

var errImagePlan = errors.New("invalid_compose_image_plan")
var imageName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@-]*$`)

// LiteralImagePlan is private staging material for a source file with explicit literal images. Never log the source document or its rendered configuration.
type LiteralImagePlan struct {
	staged   string
	expected []byte
	file     string
}

func (LiteralImagePlan) String() string     { return "private Compose image plan" }
func (p LiteralImagePlan) GoString() string { return p.String() }
func (p LiteralImagePlan) ValidateRendered(actual map[string]any) error {
	raw, e := json.Marshal(actual)
	if e != nil || p.expected == nil || !bytes.Equal(raw, p.expected) {
		return errImagePlan
	}
	return nil
}
func child(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}
func literalTree(n *yaml.Node, depth int) bool {
	if depth > 128 || n.Anchor != "" || n.Kind == yaml.AliasNode || n.Style&yaml.TaggedStyle != 0 {
		return false
	}
	if n.Kind == yaml.MappingNode {
		keys := map[string]bool{}
		for i := 0; i < len(n.Content); i += 2 {
			k := n.Content[i]
			if k.Kind != yaml.ScalarNode || k.ShortTag() != "!!str" || keys[k.Value] {
				return false
			}
			keys[k.Value] = true
		}
	}
	for _, c := range n.Content {
		if !literalTree(c, depth+1) {
			return false
		}
	}
	return true
}

func sourceServices(raw string) (*yaml.Node, error) {
	var doc yaml.Node
	d := yaml.NewDecoder(strings.NewReader(raw))
	if d.Decode(&doc) != nil || len(doc.Content) != 1 || d.Decode(new(yaml.Node)) != io.EOF || !literalTree(&doc, 0) {
		return nil, errImagePlan
	}
	root := doc.Content[0]
	sv := child(root, "services")
	if root.Kind == yaml.MappingNode && child(root, "include") == nil && sv == nil {
		return &yaml.Node{Kind: yaml.MappingNode}, nil
	}
	if child(root, "include") != nil || sv == nil || sv.Kind != yaml.MappingNode {
		return nil, errImagePlan
	}
	for i := 1; i < len(sv.Content); i += 2 {
		if child(sv.Content[i], "extends") != nil {
			return nil, errImagePlan
		}
	}
	return sv, nil
}

// PlanLiteralImages does not decide service eligibility. Call with the already resolved current bindings, never with request-supplied image names. Interpolation, overrides and markers need their own provenance checks.
func PlanLiteralImages(raw string, rendered map[string]any, targets map[string]string) (LiteralImagePlan, error) {
	return planSourceImages([]envInput{{"", raw}}, rendered, targets, nil, nil)
}
func planSourceImages(files []envInput, rendered map[string]any, targets map[string]string, env []envInput, process map[string]string) (LiteralImagePlan, error) {
	var bad LiteralImagePlan
	if len(files) == 0 || len(targets) == 0 || len(targets) > 64 {
		return bad, errImagePlan
	}
	type origin struct {
		file   envInput
		node   *yaml.Node
		starts []int
	}
	origins := map[string]origin{}
	uses := map[string]int{}
	for _, f := range files {
		if len(f.text) > 1<<20 || !utf8.ValidString(f.text) {
			return bad, errImagePlan
		}
		sv, e := sourceServices(f.text)
		if e != nil {
			return bad, e
		}
		starts := []int{0}
		for i, c := range f.text {
			if c == '\n' {
				starts = append(starts, i+1)
			}
		}
		for i := 0; i < len(sv.Content); i += 2 {
			if n := child(sv.Content[i+1], "image"); n != nil {
				origins[sv.Content[i].Value] = origin{f, n, starts}
			}
		}
		for _, v := range imageVariable.FindAllStringSubmatch(f.text, -1) {
			key := v[1]
			if key == "" {
				key = v[4]
			}
			uses[key]++
		}
	}
	actual, ok := rendered["services"].(map[string]any)
	if !ok {
		return bad, errImagePlan
	}
	expected := maps.Clone(rendered)
	services := maps.Clone(actual)
	expected["services"] = services
	// YAML columns count runes; record byte spans against the unmodified input.
	type edit struct {
		at, end int
		text    string
	}
	var edits []edit
	destination, stageRaw := files[0].path, files[0].text
	for name, image := range targets {
		o := origins[name]
		node, src, raw, starts := o.node, o.file.path, o.file.text, o.starts
		svc, _ := actual[name].(map[string]any)
		current, ok := svc["image"].(string)
		if !serviceName.MatchString(name) || !validImage(image) || !ok || !validImage(current) || node == nil || node.Kind != yaml.ScalarNode || node.ShortTag() != "!!str" {
			return bad, errImagePlan
		}
		s := maps.Clone(svc)
		s["image"] = image
		services[name] = s
		if strings.Contains(node.Value, "$") {
			file, at, end, replacement, e := dotenvReplacement(uses, node.Value, current, image, env, process)
			if e != nil {
				return bad, e
			}
			if current == image {
				continue
			}
			if len(edits) > 0 && destination != file.path {
				return bad, errImagePlan
			}
			destination = file.path
			stageRaw = file.text
			edits = append(edits, edit{at, end, replacement})
			continue
		}
		if current != node.Value {
			return bad, errImagePlan
		}
		if node.Value == image {
			continue
		}
		if len(edits) > 0 && destination != src {
			return bad, errImagePlan
		}
		destination, stageRaw = src, raw
		if node.Line < 1 || node.Line > len(starts) || node.Column < 1 {
			return bad, errImagePlan
		}
		start := starts[node.Line-1]
		for col := 1; col < node.Column; col++ {
			if start >= len(raw) || raw[start] == '\n' {
				return bad, errImagePlan
			}
			_, l := utf8.DecodeRuneInString(raw[start:])
			start += l
		}
		old := node.Value
		switch node.Style {
		case 0:
		case yaml.SingleQuotedStyle:
			old = "'" + old + "'"
		case yaml.DoubleQuotedStyle:
			old = `"` + old + `"`
		default:
			return bad, errImagePlan
		}
		if !strings.HasPrefix(raw[start:], old) {
			return bad, errImagePlan
		}
		edits = append(edits, edit{start, start + len(old), strconv.Quote(image)})
	}
	raw := stageRaw
	slices.SortFunc(edits, func(a, b edit) int { return a.at - b.at })
	var out bytes.Buffer
	last := 0
	for _, e := range edits {
		if e.at < last {
			return bad, errImagePlan
		}
		out.WriteString(raw[last:e.at])
		out.WriteString(e.text)
		last = e.end
	}
	out.WriteString(raw[last:])
	if out.Len() > 1<<20 {
		return bad, errImagePlan
	}
	frozen, e := json.Marshal(expected)
	if e != nil {
		return bad, errImagePlan
	}
	return LiteralImagePlan{staged: out.String(), expected: frozen, file: destination}, nil
}
