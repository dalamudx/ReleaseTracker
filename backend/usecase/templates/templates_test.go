package templates

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	rtpl "github.com/dalamudx/ReleaseTracker/backend/internal/adapter/templates"
)

type directRenderer struct{}

func (directRenderer) RenderMany(_ context.Context, title, body string, contexts []map[string]any) ([]rtpl.RenderedPair, error) {
	return rtpl.RenderBatch(rtpl.RenderRequest{Title: title, Body: body, Contexts: contexts})
}

func TestBuiltinValidatesAndRendersAllEventsInBothLanguages(t *testing.T) {
	r := directRenderer{}
	if err := ValidateTemplate(t.Context(), r, Builtin()); err != nil {
		t.Fatalf("ValidateTemplate(Builtin): %v", err)
	}
	for _, lang := range []string{"zh", "en"} {
		for _, ev := range Events {
			msg, err := RenderNotification(t.Context(), r, ev, SamplePayload(ev, "normal"), lang, nil, "wecom", true, "", "UTC")
			if err != nil {
				t.Fatalf("render %s/%s: %v", lang, ev, err)
			}
			if msg.Title == "" || msg.Content == "" || msg.Locale != lang || msg.FallbackError != nil {
				t.Fatalf("unexpected rendered result for %s/%s: %+v", lang, ev, msg)
			}
		}
	}
}

func TestTranslationsMacrosFallbackAndBudgets(t *testing.T) {
	r := directRenderer{}
	tpl := Builtin()
	tpl.Body = "{% macro line(s) %}{{ s.name }}{% endmacro %}{% for s in services %}{{ line(s) }}{% endfor %} {{ labels.custom }}"
	tpl.Translations = map[string]map[string]string{
		"zh": {"custom": "自定义"},
		"en": {"custom": "Custom"},
	}
	if err := ValidateTemplate(t.Context(), r, tpl); err != nil {
		t.Fatalf("validate custom template: %v", err)
	}
	msg, err := RenderNotification(t.Context(), r, "executor_run_success", SamplePayload("executor_run_success", "normal"), "zh", &tpl, "wecom", true, "", "Asia/Shanghai")
	if err != nil {
		t.Fatalf("render custom: %v", err)
	}
	if !strings.Contains(msg.Body, "自定义") || !strings.Contains(msg.Body, "service-1") || msg.Timezone != "Asia/Shanghai" {
		t.Fatalf("unexpected custom output: %+v", msg)
	}

	// Non-strict fallback recovers to built-in template.
	broken := Builtin()
	broken.Body = "{{ missing }}"
	fb, err := RenderNotification(t.Context(), r, "test", map[string]any{}, "zh", &broken, "webhook", false, "", "UTC")
	if err != nil {
		t.Fatalf("non-strict fallback failed: %v", err)
	}
	if fb.FallbackError == nil || !strings.Contains(fb.Title, "通知测试") {
		t.Fatalf("expected fallback error and builtin title, got %+v", fb)
	}

	// WeCom 4096-byte budget preserves mandatory safety lines and valid UTF-8.
	longTpl := Builtin()
	longTpl.Body = strings.Repeat("好", 4000)
	budgeted, err := RenderNotification(t.Context(), r, "executor_run_failed", SamplePayload("executor_run_failed", "timeout"), "zh", &longTpl, "wecom", true, "", "UTC")
	if err != nil {
		t.Fatalf("render budgeted: %v", err)
	}
	if len(budgeted.Content) > 4096 {
		t.Fatalf("content exceeded 4096 bytes: %d", len(budgeted.Content))
	}
	if !strings.Contains(budgeted.Body, "未确认就绪") || !strings.Contains(budgeted.Body, "不会自动回滚") {
		t.Fatalf("missing mandatory safety text: %s", budgeted.Body)
	}

	// Long URL (>1024B) rejected and invalid detailURL clears existing link.
	rel := SamplePayload("new_release", "normal").(ReleasePayload)
	rel.URL = "https://example.test/" + strings.Repeat("a", 10000)
	resLongURL, err := RenderNotification(t.Context(), r, "new_release", rel, "zh", nil, "wecom", true, "", "UTC")
	if err != nil {
		t.Fatalf("render long url: %v", err)
	}
	if len(resLongURL.Content) > 4096 || strings.Contains(resLongURL.Content, "https://example.test/") {
		t.Fatalf("long URL leaked or broke budget: %d", len(resLongURL.Content))
	}
	rel2 := SamplePayload("new_release", "normal").(ReleasePayload)
	resBadDetail, err := RenderNotification(t.Context(), r, "new_release", rel2, "en", nil, "webhook", true, "javascript:alert(1)", "UTC")
	if err != nil {
		t.Fatalf("render invalid detail url: %v", err)
	}
	if strings.Contains(resBadDetail.Content, "example.test") || strings.Contains(resBadDetail.Content, "javascript:") {
		t.Fatalf("invalid detailURL must clear link, got %s", resBadDetail.Content)
	}
}

func TestSanitizationRedactsSecretsAndPreservesHealthFields(t *testing.T) {
	ctxData := ContextFor("error", map[string]any{
		"message": "Bearer tok-secret-1 eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.sig123456 https://u:p@host/p password=pw-secret-2",
		"token":   "top-secret-3",
	}, "en", nil, "UTC")
	b, _ := json.Marshal(ctxData)
	raw := string(b)
	for _, secret := range []string{"tok-secret-1", "sig123456", "u:p@host", "pw-secret-2", "top-secret-3"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("context leaked %q: %s", secret, raw)
		}
	}

	// Nil service fields must not turn into "<nil>", and probe_diagnostics.health=nil marks native_health_absent.
	deployCtx := ContextFor("executor_run_success", map[string]any{
		"entity":                      "executor_run",
		"executor_name":               "demo",
		"status":                      "success",
		"deployment_environment_type": "docker",
		"services": []any{
			map[string]any{"service": "web", "status": "success"},
		},
		"health_check": map[string]any{
			"strategy":          "runtime_native",
			"failure_policy":    "mark_failed",
			"performed":         true,
			"outcome":           "healthy",
			"attempt_count":     2,
			"elapsed_seconds":   12,
			"probe_diagnostics": map[string]any{"health": nil},
			"services": []any{
				map[string]any{"service": "web", "status": "healthy", "method": "runtime_state"},
			},
		},
	}, "en", nil, "UTC")
	svcs := deployCtx["services"].([]map[string]any)
	if len(svcs) != 1 || svcs[0]["from_display"] != "" || svcs[0]["to_display"] != "" {
		t.Fatalf("unexpected service row (possible <nil> leak): %+v", svcs)
	}
	health := deployCtx["health"].(map[string]any)
	if health["strategy"] != "runtime_native" || health["failure_policy"] != "mark_failed" || health["service_count"] != 1 || health["native_health_absent"] != true {
		t.Fatalf("missing sanitized health fields: %+v", health)
	}
	if health["scope_label"] != Words["en"]["absent"] {
		t.Fatalf("expected native_health_absent scope label, got %v", health["scope_label"])
	}
}
