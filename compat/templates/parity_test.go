// Candidate qualification only. Do not expose this probe to non-fixture input.
package templates_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/nikolalohinski/gonja/v2/builtins"
	"github.com/nikolalohinski/gonja/v2/config"
	"github.com/nikolalohinski/gonja/v2/exec"
	"github.com/nikolalohinski/gonja/v2/loaders"
	"github.com/nikolalohinski/gonja/v2/parser"
	"github.com/nikolalohinski/gonja/v2/tokens"
)

type example struct {
	Name, Source, Field, Want string
	Data                      map[string]any
	Rejected                  bool
}

type output struct {
	bytes.Buffer
	max int
}

func (o *output) Write(p []byte) (int, error) {
	if len(p) > o.max-o.Len() {
		return 0, errors.New("output limit")
	}
	return o.Buffer.Write(p)
}

// Do not inherit bytes.Buffer.WriteString, which would bypass Write's limit.
func (o *output) WriteString(s string) (int, error) { return o.Write([]byte(s)) }

// Python's JSON decoder distinguishes an integer literal from an integral float.
func numbers(v any) any {
	switch x := v.(type) {
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n
		}
		n, err := x.Float64()
		if err != nil {
			panic(err)
		}
		return n
	case map[string]any:
		for k, y := range x {
			x[k] = numbers(y)
		}
	case []any:
		for k, y := range x {
			x[k] = numbers(y)
		}
	}
	return v
}
func render(x example) (string, error) {
	conf := config.New()
	conf.StrictUndefined = true
	conf.TrimBlocks = true
	conf.LeftStripBlocks = true
	// The engine lexer distinguishes arithmetic from literal stars in messages.
	stream := tokens.LexAll(x.Source, conf)
	for ; !stream.End(); stream.Next() {
		switch stream.Current().Type {
		case tokens.Multiply, tokens.Power:
			return "", errors.New("operator_not_allowed")
		}
	}
	if stream.IsError() {
		return "", errors.New("invalid_template")
	}
	filters := map[string]exec.FilterFunction{}
	for _, name := range []string{"default", "length", "join", "upper", "lower", "trim", "replace", "escape"} {
		fn, ok := builtins.Filters.Get(name)
		if !ok {
			return "", fmt.Errorf("missing filter %s", name)
		}
		filters[name] = fn
	}
	statements := map[string]parser.ControlStructureParser{}
	for _, name := range []string{"if", "for", "macro"} {
		fn, ok := builtins.ControlStructures.Get(name)
		if !ok {
			return "", fmt.Errorf("missing control %s", name)
		}
		statements[name] = fn
	}
	none, _ := builtins.Tests.Get("none")
	env := &exec.Environment{Context: exec.EmptyContext(), Filters: exec.NewFilterSet(filters), ControlStructures: exec.NewControlStructureSet(statements), Tests: exec.NewTestSet(map[string]exec.TestFunction{"none": none})}
	loader, err := loaders.NewMemoryLoader(map[string]string{"/case": x.Source})
	if err != nil {
		return "", err
	}
	tpl, err := exec.NewTemplate("/case", conf, loader, env)
	if err != nil {
		return "", err
	}
	o := output{max: 16000}
	if x.Field == "title" {
		o.max = 512
	}
	if err := tpl.Execute(&o, exec.NewContext(x.Data)); err != nil {
		return "", err
	}
	s := strings.TrimSpace(o.String())
	if s == "" && x.Field == "title" {
		return "", errors.New("empty title")
	}
	return s, nil
}

func TestJinjaParity(t *testing.T) {
	b, err := os.ReadFile("release.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []example
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err = dec.Decode(&cases); err != nil || len(cases) == 0 {
		t.Fatalf("invalid fixture: %v", err)
	}
	for _, x := range cases {
		numbers(x.Data)
		t.Run(x.Name, func(t *testing.T) {
			got, err := render(x)
			if x.Rejected {
				if err == nil {
					t.Errorf("Python rejected; candidate accepted")
				}
				return
			}
			if err != nil {
				t.Fatalf("Python accepted; candidate rejected: %v", err)
			}
			if got != x.Want {
				t.Errorf("output differs: want %q got %q", x.Want, got)
			}
		})
	}
}
