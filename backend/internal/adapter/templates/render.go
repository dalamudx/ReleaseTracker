package templates

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nikolalohinski/gonja/v2/builtins"
	"github.com/nikolalohinski/gonja/v2/config"
	gonjaexec "github.com/nikolalohinski/gonja/v2/exec"
	"github.com/nikolalohinski/gonja/v2/loaders"
	"github.com/nikolalohinski/gonja/v2/parser"
	"github.com/nikolalohinski/gonja/v2/tokens"
)

const (
	MaxRenderInputBytes = 512000
	MaxTitleOutputBytes = 512
	MaxBodyOutputBytes  = 16000
	MaxConcurrentRender = 2
	RenderWallTimeout   = 4 * time.Second
)

type RenderRequest struct {
	Title    string           `json:"title"`
	Body     string           `json:"body"`
	Contexts []map[string]any `json:"contexts"`
}

type RenderedPair struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

type RenderResponse struct {
	Results []RenderedPair `json:"results,omitempty"`
	Error   string         `json:"error,omitempty"`
	Line    *int           `json:"line,omitempty"`
}

type RenderError struct {
	Code string
	Line *int
}

func (e *RenderError) Error() string {
	if e.Line != nil && *e.Line > 0 {
		return fmt.Sprintf("%s (line %d)", e.Code, *e.Line)
	}
	return fmt.Sprintf("%s (line ?)", e.Code)
}

type boundedWriter struct {
	bytes.Buffer
	max int
}

func (w *boundedWriter) Write(p []byte) (int, error) {
	if len(p) > w.max-w.Len() {
		return 0, errors.New("template_output_too_large")
	}
	return w.Buffer.Write(p)
}

func (w *boundedWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

func normalizeJSONNumbers(v any) any {
	switch x := v.(type) {
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n
		}
		if f, err := x.Float64(); err == nil {
			return f
		}
		return x.String()
	case map[string]any:
		for k, val := range x {
			x[k] = normalizeJSONNumbers(val)
		}
		return x
	case []any:
		for i, val := range x {
			x[i] = normalizeJSONNumbers(val)
		}
		return x
	default:
		return v
	}
}

var gonjaLineRE = regexp.MustCompile(`(?i)line\s+(\d+)`)

func extractLine(err error) *int {
	if err == nil {
		return nil
	}
	m := gonjaLineRE.FindStringSubmatch(err.Error())
	if len(m) == 2 {
		if n, convErr := strconv.Atoi(m[1]); convErr == nil && n > 0 {
			return &n
		}
	}
	return nil
}

func safeErrorCode(err error) string {
	if err == nil {
		return "template_render_error"
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "operator_not_allowed"):
		return "operator_not_allowed"
	case strings.Contains(msg, "template_import_not_allowed"):
		return "template_import_not_allowed"
	case strings.Contains(msg, "template_output_too_large"):
		return "template_output_too_large"
	case strings.Contains(msg, "template_title_empty"):
		return "template_title_empty"
	case strings.Contains(strings.ToLower(msg), "undefined"):
		return "UndefinedError"
	case strings.Contains(strings.ToLower(msg), "filter"):
		return "TemplateAssertionError"
	case strings.Contains(strings.ToLower(msg), "syntax") || strings.Contains(strings.ToLower(msg), "unexpected") || strings.Contains(strings.ToLower(msg), "expected"):
		return "TemplateSyntaxError"
	default:
		return "TemplateError"
	}
}

func compileSafeTemplate(name, source string) (*gonjaexec.Template, error) {
	conf := config.New()
	conf.StrictUndefined = true
	conf.TrimBlocks = true
	conf.LeftStripBlocks = true

	stream := tokens.LexAll(source, conf)
	prevWasStmtBegin := false
	for ; !stream.End(); stream.Next() {
		tok := stream.Current()
		line := tok.Line
		switch tok.Type {
		case tokens.Multiply, tokens.Power:
			return nil, &RenderError{Code: "operator_not_allowed", Line: &line}
		case tokens.BlockBegin:
			prevWasStmtBegin = true
			continue
		case tokens.Name:
			if strings.HasPrefix(tok.Val, "__") {
				return nil, &RenderError{Code: "SecurityError", Line: &line}
			}
			if prevWasStmtBegin {
				switch tok.Val {
				case "include", "import", "from", "extends":
					return nil, &RenderError{Code: "template_import_not_allowed", Line: &line}
				}
			}
		}
		if tok.Type != tokens.Whitespace {
			prevWasStmtBegin = false
		}
	}
	if stream.IsError() {
		return nil, &RenderError{Code: "TemplateSyntaxError"}
	}

	filters := map[string]gonjaexec.FilterFunction{}
	for _, fname := range []string{"default", "length", "join", "upper", "lower", "trim", "replace", "escape"} {
		fn, ok := builtins.Filters.Get(fname)
		if !ok {
			return nil, &RenderError{Code: "TemplateError"}
		}
		filters[fname] = fn
	}
	statements := map[string]parser.ControlStructureParser{}
	for _, sname := range []string{"if", "for", "macro"} {
		fn, ok := builtins.ControlStructures.Get(sname)
		if !ok {
			return nil, &RenderError{Code: "TemplateError"}
		}
		statements[sname] = fn
	}
	noneTest, _ := builtins.Tests.Get("none")
	env := &gonjaexec.Environment{
		Context:           gonjaexec.EmptyContext(),
		Filters:           gonjaexec.NewFilterSet(filters),
		ControlStructures: gonjaexec.NewControlStructureSet(statements),
		Tests:             gonjaexec.NewTestSet(map[string]gonjaexec.TestFunction{"none": noneTest}),
	}
	loader, err := loaders.NewMemoryLoader(map[string]string{name: source})
	if err != nil {
		return nil, &RenderError{Code: safeErrorCode(err), Line: extractLine(err)}
	}
	tpl, err := gonjaexec.NewTemplate(name, conf, loader, env)
	if err != nil {
		return nil, &RenderError{Code: safeErrorCode(err), Line: extractLine(err)}
	}
	return tpl, nil
}

func RenderBatch(req RenderRequest) ([]RenderedPair, error) {
	titleTpl, err := compileSafeTemplate("/title", req.Title)
	if err != nil {
		return nil, err
	}
	bodyTpl, err := compileSafeTemplate("/body", req.Body)
	if err != nil {
		return nil, err
	}
	results := make([]RenderedPair, 0, len(req.Contexts))
	for _, rawCtx := range req.Contexts {
		ctxData := map[string]any{}
		for k, v := range rawCtx {
			ctxData[k] = normalizeJSONNumbers(v)
		}
		tOut := boundedWriter{max: MaxTitleOutputBytes}
		if err := titleTpl.Execute(&tOut, gonjaexec.NewContext(ctxData)); err != nil {
			return nil, &RenderError{Code: safeErrorCode(err), Line: extractLine(err)}
		}
		title := strings.TrimSpace(tOut.String())
		if title == "" {
			return nil, &RenderError{Code: "template_title_empty"}
		}
		bOut := boundedWriter{max: MaxBodyOutputBytes}
		if err := bodyTpl.Execute(&bOut, gonjaexec.NewContext(ctxData)); err != nil {
			return nil, &RenderError{Code: safeErrorCode(err), Line: extractLine(err)}
		}
		results = append(results, RenderedPair{
			Title: title,
			Body:  strings.TrimSpace(bOut.String()),
		})
	}
	return results, nil
}

// RunSubcommand implements the isolated JSON-only "render-template" subcommand.
func RunSubcommand(stdin io.Reader, stdout io.Writer) int {
	writeErr := func(code string, line *int) int {
		if len(code) > 80 {
			code = code[:80]
		}
		_ = json.NewEncoder(stdout).Encode(RenderResponse{Error: code, Line: line})
		return 1
	}
	if err := applyChildResourceLimits(); err != nil {
		return writeErr("template_resource_limit", nil)
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, MaxRenderInputBytes+1))
	if err != nil {
		return writeErr("template_input_invalid", nil)
	}
	if len(raw) > MaxRenderInputBytes {
		return writeErr("template_input_too_large", nil)
	}
	var req RenderRequest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&req); err != nil {
		return writeErr("template_input_invalid", nil)
	}
	results, err := RenderBatch(req)
	if err != nil {
		var re *RenderError
		if errors.As(err, &re) {
			return writeErr(re.Code, re.Line)
		}
		return writeErr(safeErrorCode(err), extractLine(err))
	}
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(RenderResponse{Results: results}); err != nil {
		return 1
	}
	return 0
}

type SubprocessRenderer struct {
	Binary  string
	Timeout time.Duration
	slots   chan struct{}
}

func NewSubprocessRenderer(binary string) *SubprocessRenderer {
	if binary == "" {
		binary, _ = os.Executable()
	}
	return &SubprocessRenderer{
		Binary:  binary,
		Timeout: RenderWallTimeout,
		slots:   make(chan struct{}, MaxConcurrentRender),
	}
}

func (r *SubprocessRenderer) RenderMany(ctx context.Context, title, body string, contexts []map[string]any) ([]RenderedPair, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(RenderRequest{Title: title, Body: body, Contexts: contexts}); err != nil {
		return nil, errors.New("template_input_invalid")
	}
	if buf.Len() > MaxRenderInputBytes {
		return nil, errors.New("template_input_too_large")
	}
	if r.slots == nil {
		r.slots = make(chan struct{}, MaxConcurrentRender)
	}
	select {
	case r.slots <- struct{}{}:
		defer func() { <-r.slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	timeout := r.Timeout
	if timeout <= 0 {
		timeout = RenderWallTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, r.Binary, "render-template")
	cmd.Env = []string{"GOMAXPROCS=1"}
	cmd.Stdin = bytes.NewReader(buf.Bytes())
	stdout := boundedWriter{max: 2 << 20}
	cmd.Stdout = &stdout
	cmd.Stderr = nil
	err := cmd.Run()
	if ctx.Err() != nil && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, ctx.Err()
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		return nil, errors.New("template_timeout")
	}
	var resp RenderResponse
	if json.Unmarshal(stdout.Bytes(), &resp) != nil {
		return nil, errors.New("template_resource_limit")
	}
	if err != nil || resp.Error != "" {
		code := resp.Error
		if code == "" {
			code = "template_resource_limit"
		}
		return nil, &RenderError{Code: code, Line: resp.Line}
	}
	return resp.Results, nil
}
