package templates

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type m0Vector struct {
	Name     string         `json:"Name"`
	Source   string         `json:"Source"`
	Field    string         `json:"Field"`
	Want     string         `json:"Want"`
	Data     map[string]any `json:"Data"`
	Rejected bool           `json:"Rejected"`
}

func resolveRenderBinary(t *testing.T) string {
	t.Helper()
	if p := os.Getenv("RT_RENDER_BIN"); p != "" {
		return p
	}
	bin := filepath.Join(t.TempDir(), "releasetracker")
	cmd := exec.Command("go", "build", "-o", bin, "../../../cmd/releasetracker")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build releasetracker: %v\n%s", err, out)
	}
	return bin
}

func loadM0Vectors(t *testing.T) []m0Vector {
	t.Helper()
	path := os.Getenv("RT_TEMPLATE_VECTORS")
	if path == "" {
		path = filepath.Join("..", "..", "..", "..", "compat", "templates", "release.json")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read vectors %s: %v", path, err)
	}
	var cases []m0Vector
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&cases); err != nil || len(cases) == 0 {
		t.Fatalf("decode vectors: %v", err)
	}
	return cases
}

func TestReleasedM0TemplateVectorsByteParity(t *testing.T) {
	bin := resolveRenderBinary(t)
	renderer := NewSubprocessRenderer(bin)
	cases := loadM0Vectors(t)
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			title, body := "ok", "ok"
			if tc.Field == "title" {
				title = tc.Source
			} else {
				body = tc.Source
			}
			pairs, err := renderer.RenderMany(t.Context(), title, body, []map[string]any{tc.Data})
			if tc.Rejected {
				if err == nil {
					t.Fatalf("expected rejection for %s, got %+v", tc.Name, pairs)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %s: %v", tc.Name, err)
			}
			if len(pairs) != 1 {
				t.Fatalf("expected 1 pair, got %d", len(pairs))
			}
			got := pairs[0].Body
			if tc.Field == "title" {
				got = pairs[0].Title
			}
			if got != tc.Want {
				t.Fatalf("byte mismatch:\nwant: %q\ngot:  %q", tc.Want, got)
			}
		})
	}
}

func TestErrorLinesAndSafeMessagesNeverLeakSecrets(t *testing.T) {
	canary := "canary-secret-9981"
	ctxData := map[string]any{
		"subject": map[string]any{"name": canary},
		"secret":  canary,
	}
	cases := []struct {
		name     string
		title    string
		body     string
		wantCode string
		wantLine string
	}{
		{
			name:     "multiply_line_3",
			title:    "ok",
			body:     "line1\nline2\n{{ 'x' * 10 }}",
			wantCode: "operator_not_allowed",
			wantLine: "(line 3)",
		},
		{
			name:     "power_line_2",
			title:    "ok",
			body:     "line1\n{{ 2 ** 8 }}",
			wantCode: "operator_not_allowed",
			wantLine: "(line 2)",
		},
		{
			name:     "include_trimmed_line_2",
			title:    "ok",
			body:     "line1\n{%- include '/etc/passwd' %}",
			wantCode: "template_import_not_allowed",
			wantLine: "(line 2)",
		},
		{
			name:     "import_line_1",
			title:    "ok",
			body:     "{% import 'x' as y %}",
			wantCode: "template_import_not_allowed",
			wantLine: "(line 1)",
		},
		{
			name:     "extends_line_2",
			title:    "ok",
			body:     "hello\n{% extends 'base' %}",
			wantCode: "template_import_not_allowed",
			wantLine: "(line 2)",
		},
		{
			name:     "dunder_class_line_2",
			title:    "ok",
			body:     "hello\n{{ subject.__class__ }}",
			wantCode: "SecurityError",
			wantLine: "(line 2)",
		},
		{
			name:     "cycler_globals_line_1",
			title:    "ok",
			body:     "{{ cycler.__init__.__globals__ }}",
			wantCode: "SecurityError",
			wantLine: "(line 1)",
		},
		{
			name:     "undefined_field",
			title:    "ok",
			body:     "{{ missing.field }}",
			wantCode: "UndefinedError",
			wantLine: "(line",
		},
		{
			name:     "unknown_filter",
			title:    "ok",
			body:     "{{ subject.name | unknown_filter }}",
			wantCode: "TemplateAssertionError",
			wantLine: "(line",
		},
		{
			name:     "syntax_error",
			title:    "ok",
			body:     "{% if subject %}",
			wantCode: "TemplateSyntaxError",
			wantLine: "(line",
		},
		{
			name:     "empty_title",
			title:    "   ",
			body:     "hello",
			wantCode: "template_title_empty",
			wantLine: "(line ?)",
		},
		{
			name:     "title_output_too_large",
			title:    strings.Repeat("a", MaxTitleOutputBytes+1),
			body:     "ok",
			wantCode: "template_output_too_large",
			wantLine: "(line",
		},
		{
			name:     "body_output_too_large",
			title:    "ok",
			body:     strings.Repeat("b", MaxBodyOutputBytes+1),
			wantCode: "template_output_too_large",
			wantLine: "(line",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := RenderBatch(RenderRequest{
				Title:    tc.title,
				Body:     tc.body,
				Contexts: []map[string]any{ctxData},
			})
			if err == nil {
				t.Fatalf("expected error")
			}
			msg := err.Error()
			if !strings.Contains(msg, tc.wantCode) {
				t.Fatalf("expected code %q in %q", tc.wantCode, msg)
			}
			if !strings.Contains(msg, tc.wantLine) {
				t.Fatalf("expected line marker %q in %q", tc.wantLine, msg)
			}
			if strings.Contains(msg, canary) {
				t.Fatalf("error leaked secret context value: %q", msg)
			}
		})
	}
}

func TestSubprocessLimitsConcurrencyTimeoutAndRecovery(t *testing.T) {
	bin := resolveRenderBinary(t)
	r := NewSubprocessRenderer(bin)

	// 1. Input size limit (parent + child subcommand directly).
	oversized := map[string]any{"blob": strings.Repeat("x", MaxRenderInputBytes)}
	if _, err := r.RenderMany(t.Context(), "ok", "{{ blob }}", []map[string]any{oversized}); err == nil || !strings.Contains(err.Error(), "template_input_too_large") {
		t.Fatalf("expected template_input_too_large from parent, got %v", err)
	}
	cmd := exec.CommandContext(t.Context(), bin, "render-template")
	cmd.Env = []string{"GOMAXPROCS=1"}
	cmd.Stdin = bytes.NewReader(bytes.Repeat([]byte("a"), MaxRenderInputBytes+10))
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err == nil {
		t.Fatalf("expected subcommand to reject oversized stdin")
	}
	var resp RenderResponse
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil || resp.Error != "template_input_too_large" {
		t.Fatalf("expected template_input_too_large from child, got %q (err=%v)", out.String(), err)
	}

	// 2. Output size limit via loop in subprocess.
	loopCtx := map[string]any{"items": []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}}
	bigLoop := "{% for i in items %}" + strings.Repeat("z", 2500) + "{% endfor %}"
	if _, err := r.RenderMany(t.Context(), "ok", bigLoop, []map[string]any{loopCtx}); err == nil || !strings.Contains(err.Error(), "template_output_too_large") {
		t.Fatalf("expected template_output_too_large, got %v", err)
	}

	// 3. Concurrency cap (MaxConcurrentRender = 2) and context cancellation while waiting.
	slowBody := "{% for a in items %}{% for b in items %}{% for c in items %}{% endfor %}{% endfor %}{% endfor %}ok"
	slowCtx := map[string]any{"items": make([]int, 25)}
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pairs, err := r.RenderMany(t.Context(), "t", slowBody, []map[string]any{slowCtx})
			if err != nil {
				errs <- err
				return
			}
			if len(pairs) != 1 || pairs[0].Body != "ok" {
				errs <- errors.New("unexpected output")
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent render failed: %v", err)
	}
	r.slots <- struct{}{}
	r.slots <- struct{}{}
	cancelCtx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err := r.RenderMany(cancelCtx, "ok", "ok", []map[string]any{{}})
	<-r.slots
	<-r.slots
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded waiting for slot, got %v", err)
	}

	// 4. Wall timeout kills runaway nested loop, and a subsequent render recovers immediately.
	short := NewSubprocessRenderer(bin)
	short.Timeout = 500 * time.Millisecond
	deep := strings.Repeat("{% for x in items %}", 6) + strings.Repeat("{% endfor %}", 6)
	items12 := map[string]any{"items": []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}}
	started := time.Now()
	_, err = short.RenderMany(t.Context(), "ok", deep, []map[string]any{items12})
	if err == nil || !strings.Contains(err.Error(), "template_timeout") {
		t.Fatalf("expected template_timeout, got %v", err)
	}
	if time.Since(started) > 3*time.Second {
		t.Fatalf("timeout took too long: %v", time.Since(started))
	}
	pairs, err := short.RenderMany(t.Context(), "recovered", "{{ v }}", []map[string]any{{"v": "healthy"}})
	if err != nil || len(pairs) != 1 || pairs[0].Body != "healthy" {
		t.Fatalf("render after timeout failed: %v %+v", err, pairs)
	}
}

func TestLinuxChildMemoryAndCPULimitsHelper(t *testing.T) {
	mode := os.Getenv("RT_TEMPLATE_RLIMIT_CHILD")
	if mode == "" {
		return
	}
	if err := applyChildResourceLimits(); err != nil {
		os.Exit(70)
	}
	switch mode {
	case "memory":
		var blocks [][]byte
		for i := 0; i < 40; i++ {
			b := make([]byte, 8<<20)
			for n := 0; n < len(b); n += 4096 {
				b[n] = 1
			}
			blocks = append(blocks, b)
		}
		runtime.KeepAlive(blocks)
		os.Exit(72)
	case "cpu":
		for {
			runtime.Gosched()
		}
	default:
		os.Exit(73)
	}
}

func TestLinuxResourceLimitProtection(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux rlimit check only")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"memory", "cpu"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, self, "-test.run=^TestLinuxChildMemoryAndCPULimitsHelper$")
			cmd.Env = []string{"RT_TEMPLATE_RLIMIT_CHILD=" + mode, "GOMAXPROCS=1"}
			out, runErr := cmd.CombinedOutput()
			if runErr == nil {
				t.Fatalf("%s child unexpectedly succeeded", mode)
			}
			if cmd.ProcessState == nil {
				t.Fatalf("missing process state: %v", runErr)
			}
			if mode == "memory" && cmd.ProcessState.ExitCode() == 72 {
				t.Fatalf("memory limit did not trigger; output=%s", out)
			}
			if mode == "cpu" && errors.Is(ctx.Err(), context.DeadlineExceeded) {
				t.Fatalf("cpu rlimit did not terminate child before wall deadline")
			}
		})
	}
	r := NewSubprocessRenderer(resolveRenderBinary(t))
	pairs, err := r.RenderMany(t.Context(), "ok", "{{ v }}", []map[string]any{{"v": "after-rlimit"}})
	if err != nil || len(pairs) != 1 || pairs[0].Body != "after-rlimit" {
		t.Fatalf("render after rlimit tests failed: %v %+v", err, pairs)
	}
}
