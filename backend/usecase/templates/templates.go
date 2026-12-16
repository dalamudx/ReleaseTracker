package templates

import (
	"context"
	"errors"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"math"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	rtpl "github.com/dalamudx/ReleaseTracker/backend/internal/adapter/templates"
)

var (
	ErrRender       = errors.New("template render error")
	ErrConflict     = errors.New("notification_template_conflict")
	ErrNameExists   = errors.New("notification_template_name_exists")
	ErrNotFound     = errors.New("notification_template_not_found")
	ErrInUse        = errors.New("notification_template_in_use")
	ErrInvalidInput = errors.New("invalid_template_input")
)

type RenderFailure struct {
	Detail string
}

func (e *RenderFailure) Error() string { return e.Detail }
func (e *RenderFailure) Unwrap() error { return ErrRender }

type InputFailure struct {
	Detail string
}

func (e *InputFailure) Error() string { return e.Detail }
func (e *InputFailure) Unwrap() error { return ErrInvalidInput }

var Events = []string{
	"new_release",
	"republish",
	"executor_run_success",
	"executor_run_failed",
	"executor_run_skipped",
	"executor_health_check_result",
	"executor_approval_required",
	"executor_deployment_blocked",
	"error",
	"test",
}

var eventSet = func() map[string]bool {
	m := make(map[string]bool, len(Events))
	for _, e := range Events {
		m[e] = true
	}
	return m
}()

func IsValidEvent(e string) bool { return eventSet[e] }

var Titles = map[string][]string{
	"zh": {
		"发现新版本",
		"版本重新发布",
		"部署完成",
		"部署未完成",
		"已跳过部署",
		"服务核验结果",
		"需要确认部署",
		"部署已阻断",
		"任务处理异常",
		"通知测试",
	},
	"en": {
		"New release detected",
		"Release republished",
		"Deployment completed",
		"Deployment incomplete",
		"Deployment skipped",
		"Readiness check result",
		"Deployment approval required",
		"Deployment blocked",
		"Task processing error",
		"Test notification",
	},
}

var Words = map[string]map[string]string{
	"zh": {
		"version":            "版本",
		"source":             "来源",
		"channel":            "渠道",
		"published":          "发布时间",
		"service_changes":    "服务变更",
		"verification":       "服务核验",
		"view_details":       "查看详情",
		"runtime":            "部署环境类型",
		"result":             "结果",
		"from_version":       "原版本",
		"to_version":         "目标版本",
		"notes":              "发布说明",
		"test_message":       "这是一条来自 ReleaseTracker 的测试通知。",
		"unknown":            "未知",
		"healthy":            "核验通过",
		"unhealthy":          "核验未通过",
		"pending":            "等待就绪",
		"timeout":            "在规定时间内未确认就绪",
		"error":              "探测错误",
		"unsupported":        "不支持核验",
		"superseded":         "已被后续变更取代",
		"skipped":            "已跳过",
		"success":            "成功",
		"failed":             "失败",
		"runtime_native":     "原生核验",
		"runtime_state":      "容器运行状态",
		"kubernetes_rollout": "负载滚动更新",
		"helm_status":        "Helm 状态",
		"http":               "HTTP",
		"tcp":                "TCP",
		"elapsed":            "核验耗时",
		"seconds":            "秒",
		"not_checked":        "未执行健康检查",
		"scope":              "仅验证运行时就绪，未验证业务健康。",
		"absent":             "未配置原生 Healthcheck，仅验证容器运行状态。",
		"attention":          "请查看执行记录确认远端状态；不会自动回滚或重新部署。",
		"recheck":            "只读重新核验",
		"prerelease":         "预发布",
		"more":               "其余服务请查看执行记录",
		"digest":             "制品指纹",
		"reason":             "原因",
	},
	"en": {
		"version":            "Version",
		"source":             "Source",
		"channel":            "Channel",
		"published":          "Published",
		"service_changes":    "Service changes",
		"verification":       "Readiness check",
		"view_details":       "View details",
		"runtime":            "Deployment environment type",
		"result":             "Result",
		"from_version":       "From version",
		"to_version":         "Target version",
		"notes":              "Release notes",
		"test_message":       "This is a test notification from ReleaseTracker.",
		"unknown":            "Unknown",
		"healthy":            "Verification passed",
		"unhealthy":          "Verification failed",
		"pending":            "Waiting for readiness",
		"timeout":            "Readiness not confirmed before the deadline",
		"error":              "Probe error",
		"unsupported":        "Verification unsupported",
		"superseded":         "Superseded by a later change",
		"skipped":            "Skipped",
		"success":            "Success",
		"failed":             "Failed",
		"runtime_native":     "Native verification",
		"runtime_state":      "Container state",
		"kubernetes_rollout": "Workload rollout",
		"helm_status":        "Helm status",
		"http":               "HTTP",
		"tcp":                "TCP",
		"elapsed":            "Verification duration",
		"seconds":            "s",
		"not_checked":        "Health check not performed",
		"scope":              "Runtime readiness only; business health has not been verified.",
		"absent":             "No native Healthcheck configured; only container running state verified.",
		"attention":          "Check the execution record and remote state. No automatic rollback or redeployment.",
		"recheck":            "Read-only readiness recheck",
		"prerelease":         "Pre-release",
		"more":               "See the execution record for remaining services",
		"digest":             "Digest",
		"reason":             "Reason",
	},
}

const DefaultTitle = "{{ labels.events[event] }} · {{ subject.name }}"

const DefaultBody = "{% if release %}\n" +
	"{{ labels.version }}: {{ release.version }}{% if release.prerelease %} ({{ labels.prerelease }}){% endif %}\n" +
	"{{ '' }}\n" +
	"{{ labels.source }}: {{ release.source }}\n" +
	"{% if release.channel %}{{ labels.channel }}: {{ release.channel }}\n" +
	"{% endif %}{{ labels.published }}: {{ release.published_at }}\n" +
	"{% if release.digest %}{{ labels.digest }}: {{ release.digest }}\n" +
	"{% endif %}{% if release.notes %}\n\n" +
	"{{ labels.notes }}:\n" +
	"{{ release.notes }}\n" +
	"{% endif %}{% endif %}\n" +
	"{% if runtime %}{{ labels.runtime }}: {{ runtime }}\n\n" +
	"{% endif %}\n" +
	"{% if services %}{{ labels.service_changes }}:\n" +
	"{% for service in services %}\n" +
	"• {{ service.name }}{% if service.from_display or service.to_display %}: {{ service.from_display }} → {{ service.to_display }}{% endif %}{% if service.check_label %} · {{ service.check_label }} ({{ service.method_label }}){% endif %}\n\n" +
	"{% endfor %}\n" +
	"{{ '' }}\n" +
	"{% if service_count > services|length %}{{ labels.more }} ({{ service_count }})\n\n" +
	"{% endif %}\n" +
	"{% elif from_version or to_version %}{{ labels.from_version }}: {{ from_version }}\n" +
	"{{ labels.to_version }}: {{ to_version }}\n\n" +
	"{% endif %}\n" +
	"{% if health %}{{ labels.verification }}: {{ health.outcome_label }}\n" +
	"{% if health.elapsed_seconds is not none %}{{ labels.elapsed }}: {{ health.elapsed_seconds }} {{ labels.seconds }}\n" +
	"{% endif %}{% endif %}\n" +
	"{% if reason %}{{ labels.reason }}: {{ reason }}\n" +
	"{% endif %}{% if timestamp and not release %}{{ timestamp }}\n" +
	"{% endif %}{% if category == 'test' %}{{ labels.test_message }}{% endif %}\n"

type Template struct {
	ID              *int64                       `json:"id"`
	Name            string                       `json:"name"`
	Title           string                       `json:"title"`
	Body            string                       `json:"body"`
	Translations    map[string]map[string]string `json:"translations"`
	Revision        int                          `json:"revision"`
	UpdatedAt       *string                      `json:"updated_at,omitempty"`
	ReferencesCount *int                         `json:"references_count,omitempty"`
}

func Builtin() Template {
	return Template{
		ID:           nil,
		Name:         "ReleaseTracker",
		Title:        DefaultTitle,
		Body:         DefaultBody,
		Translations: map[string]map[string]string{},
		Revision:     1,
	}
}

func ValidateInput(t *Template) error {
	t.Name = strings.TrimSpace(t.Name)
	if t.Name == "" {
		return &InputFailure{Detail: "name_required"}
	}
	if utf8.RuneCountInString(t.Name) > 80 {
		return &InputFailure{Detail: "name_too_long"}
	}
	if utf8.RuneCountInString(t.Title) < 1 || utf8.RuneCountInString(t.Title) > 2048 {
		return &InputFailure{Detail: "invalid_title_length"}
	}
	if utf8.RuneCountInString(t.Body) < 1 || utf8.RuneCountInString(t.Body) > 12000 {
		return &InputFailure{Detail: "invalid_body_length"}
	}
	if t.Revision < 1 {
		return &InputFailure{Detail: "invalid_revision"}
	}
	if t.Translations == nil {
		t.Translations = map[string]map[string]string{}
	}
	for lang, entries := range t.Translations {
		if lang != "zh" && lang != "en" {
			return &InputFailure{Detail: "unsupported_language"}
		}
		if len(entries) > 80 {
			return &InputFailure{Detail: "translations_too_large"}
		}
		for k, v := range entries {
			if utf8.RuneCountInString(k) > 80 || utf8.RuneCountInString(v) > 500 {
				return &InputFailure{Detail: "translations_too_large"}
			}
		}
	}
	return nil
}

type Renderer interface {
	RenderMany(ctx context.Context, title, body string, contexts []map[string]any) ([]rtpl.RenderedPair, error)
}

var (
	tokenRedactRE  = regexp.MustCompile("(?i)(Bearer|Basic|Token)\\s+\\S+")
	jwtRedactRE    = regexp.MustCompile("eyJ[A-Za-z0-9_\\-]+\\.[A-Za-z0-9_\\-]+\\.[A-Za-z0-9_\\-]+")
	urlRedactRE    = regexp.MustCompile("[a-zA-Z][a-zA-Z0-9+.-]*://\\S+")
	secretRedactRE = regexp.MustCompile("(?i)(password|secret|token|api[_-]?key)\\s*[:=]\\s*\\S+")
	safeSvcNameRE  = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_./-]{0,127}$")
)

func safeScalarText(v string) string {
	v = tokenRedactRE.ReplaceAllString(v, "***REDACTED***")
	v = jwtRedactRE.ReplaceAllString(v, "***REDACTED***")
	v = urlRedactRE.ReplaceAllString(v, "[redacted URL]")
	v = secretRedactRE.ReplaceAllString(v, "$1=[redacted]")
	runes := []rune(v)
	if len(runes) > 500 {
		v = string(runes[:500])
	}
	return v
}

func safeOptionalScalar(v any) any {
	switch x := v.(type) {
	case string:
		return safeScalarText(x)
	case nil, bool, int, int64, float64:
		return x
	default:
		return nil
	}
}

func SafeText(v any, limit int) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		if x == "" {
			return ""
		}
	case bool:
		if !x {
			return ""
		}
	case int:
		if x == 0 {
			return ""
		}
	case int64:
		if x == 0 {
			return ""
		}
	case float64:
		if x == 0 {
			return ""
		}
	}
	s := safeScalarText(fmt.Sprint(v))
	if limit > 0 {
		runes := []rune(s)
		if len(runes) > limit {
			s = string(runes[:limit])
		}
	}
	r := strings.NewReplacer("<", "‹", ">", "›", "[", "［", "]", "］")
	return r.Replace(s)
}

func SafeURL(raw string) *string {
	if raw == "" || len(raw) > 1024 {
		return nil
	}
	for _, ch := range raw {
		if unicode.IsSpace(ch) || ch == '<' || ch == '>' || ch == '"' {
			return nil
		}
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" {
		return nil
	}
	out := strings.NewReplacer("(", "%28", ")", "%29", "\n", "").Replace(raw)
	return &out
}

func FormatLocalizedTime(v any, tzName string) string {
	if v == nil {
		return ""
	}
	var t time.Time
	switch x := v.(type) {
	case time.Time:
		t = x
	case int:
		t = time.Unix(int64(x), 0).UTC()
	case int64:
		t = time.Unix(x, 0).UTC()
	case float64:
		sec := int64(x)
		t = time.Unix(sec, int64((x-float64(sec))*1e9)).UTC()
	case string:
		var ok bool
		val := strings.TrimSpace(x)
		if val == "" {
			return ""
		}
		for _, layout := range []string{
			time.RFC3339Nano,
			time.RFC3339,
			"2006-01-02 15:04:05.999999Z07:00",
			"2006-01-02 15:04:05Z07:00",
			"2006-01-02T15:04:05.999999",
			"2006-01-02T15:04:05",
			"2006-01-02 15:04:05.999999",
			"2006-01-02 15:04:05",
			"2006-01-02",
		} {
			if parsed, err := time.Parse(layout, val); err == nil {
				t, ok = parsed, true
				break
			}
		}
		if !ok {
			return val
		}
	default:
		return fmt.Sprint(v)
	}
	loc := time.UTC
	if tzName != "" {
		if loaded, err := time.LoadLocation(tzName); err == nil {
			loc = loaded
		}
	}
	return t.In(loc).Format("2006-01-02 15:04:05")
}

type ReleasePayload struct {
	TrackerName    string
	Name           string
	Version        string
	TagName        string
	TrackerType    string
	ChannelName    string
	Prerelease     bool
	PublishedAt    any
	URL            string
	Body           string
	ArtifactDigest string
}

func healthCheckPerformed(payload map[string]any) bool {
	h, ok := payload["health_check"].(map[string]any)
	if !ok || h == nil {
		return false
	}
	strat, _ := h["strategy"].(string)
	if strat == "" || strat == "none" {
		return false
	}
	outcome, _ := h["outcome"].(string)
	if outcome == "" || outcome == "skipped" || outcome == "not_performed" {
		return false
	}
	if perf, ok := h["performed"].(bool); ok && !perf {
		return false
	}
	if perf, ok := h["performed"].(bool); ok && perf {
		return true
	}
	if cnt, ok := h["attempt_count"]; ok && fmt.Sprint(cnt) == "0" {
		return false
	}
	return true
}

func SanitizePayload(payload map[string]any) map[string]any {
	allowedKeys := []string{
		"entity", "executor_id", "executor_name", "tracker_name", "tracker_source_id",
		"deployment_environment_type", "target_mode", "run_id", "status", "started_at", "finished_at",
		"from_version", "to_version",
	}
	res := map[string]any{}
	for _, k := range allowedKeys {
		if v, exists := payload[k]; exists {
			switch x := v.(type) {
			case string:
				res[k] = safeScalarText(x)
			case nil, bool, int, int64, float64:
				res[k] = x
			default:
				res[k] = nil
			}
		}
	}
	prefix := "Deployment result: "
	if payload["entity"] == "executor_health_recheck" {
		prefix = "Read-only readiness recheck: "
	}
	statusStr, _ := res["status"].(string)
	if statusStr == "" {
		statusStr = "unknown"
	}
	res["message"] = prefix + statusStr

	allowedSvcStatus := map[string]bool{
		"success": true, "failed": true, "skipped": true,
		"healthy": true, "unhealthy": true, "pending": true, "timeout": true,
	}
	allowedMethods := map[string]bool{
		"runtime_native": true, "runtime_state": true, "kubernetes_rollout": true,
		"helm_status": true, "http": true, "tcp": true,
	}
	if rawSvcs, ok := payload["services"].([]map[string]any); ok {
		svcs := make([]map[string]any, 0, len(rawSvcs))
		for i, row := range rawSvcs {
			if i >= 100 {
				break
			}
			st, _ := row["status"].(string)
			if !allowedSvcStatus[st] {
				st = "unknown"
			}
			meth, _ := row["method"].(string)
			if !allowedMethods[meth] {
				meth = "unknown"
			}
			svcs = append(svcs, map[string]any{
				"service":      safeOptionalScalar(row["service"]),
				"from_version": safeOptionalScalar(row["from_version"]),
				"to_version":   safeOptionalScalar(row["to_version"]),
				"status":       st,
				"method":       meth,
			})
		}
		res["services"] = svcs
	} else if rawAny, ok := payload["services"].([]any); ok {
		svcs := make([]map[string]any, 0, len(rawAny))
		for i, item := range rawAny {
			if i >= 100 {
				break
			}
			row, ok := item.(map[string]any)
			if !ok {
				continue
			}
			st, _ := row["status"].(string)
			if !allowedSvcStatus[st] {
				st = "unknown"
			}
			meth, _ := row["method"].(string)
			if !allowedMethods[meth] {
				meth = "unknown"
			}
			svcs = append(svcs, map[string]any{
				"service":      safeOptionalScalar(row["service"]),
				"from_version": safeOptionalScalar(row["from_version"]),
				"to_version":   safeOptionalScalar(row["to_version"]),
				"status":       st,
				"method":       meth,
			})
		}
		res["services"] = svcs
	}

	if healthCheckPerformed(payload) {
		h := payload["health_check"].(map[string]any)
		outcome, _ := h["outcome"].(string)
		switch outcome {
		case "healthy", "unhealthy", "error", "unknown", "timeout", "unsupported", "superseded":
		default:
			outcome = "unknown"
		}
		var diagParts []string
		diagParts = append(diagParts, outcome)
		for _, k := range []string{"last_error", "error_category"} {
			if v, ok := h[k]; ok && v != nil {
				diagParts = append(diagParts, fmt.Sprint(v))
			}
		}
		if pd, ok := h["probe_diagnostics"].(map[string]any); ok {
			if v, ok := pd["error_category"]; ok && v != nil {
				diagParts = append(diagParts, fmt.Sprint(v))
			}
		}
		diag := strings.ToLower(strings.Join(diagParts, " "))
		if (outcome == "unhealthy" || outcome == "error" || outcome == "unknown") && (strings.Contains(diag, "timeout") || strings.Contains(diag, "timed out")) {
			outcome = "timeout"
		}
		summary := map[string]any{"outcome": outcome, "performed": true}
		allowedCheckStatus := map[string]bool{
			"healthy": true, "unhealthy": true, "pending": true, "timeout": true,
			"unknown": true, "unsupported": true, "superseded": true, "skipped": true, "error": true,
		}
		addCheckRows := func(rows []map[string]any) {
			out := make([]map[string]any, 0, len(rows))
			for _, svc := range rows {
				name, _ := svc["service"].(string)
				if !safeSvcNameRE.MatchString(name) {
					name = "[redacted service]"
				}
				st, _ := svc["status"].(string)
				if !allowedCheckStatus[st] {
					st = "unknown"
				}
				meth, _ := svc["method"].(string)
				if !allowedMethods[meth] {
					meth = "unknown"
				}
				out = append(out, map[string]any{"service": name, "status": st, "method": meth})
			}
			summary["services"] = out
			summary["service_count"] = len(out)
		}
		if rawRows, ok := h["services"].([]map[string]any); ok {
			addCheckRows(rawRows)
		} else if rawAny, ok := h["services"].([]any); ok {
			var conv []map[string]any
			for _, item := range rawAny {
				if m, ok := item.(map[string]any); ok {
					conv = append(conv, m)
				}
			}
			addCheckRows(conv)
		}
		allowedStratPolicy := map[string]bool{
			"auto": true, "runtime_native": true, "http": true, "tcp": true,
			"mark_failed": true, "mark_degraded": true,
		}
		for _, k := range []string{"strategy", "failure_policy"} {
			v, _ := h[k].(string)
			if allowedStratPolicy[v] {
				summary[k] = v
			} else {
				summary[k] = "unknown"
			}
		}
		for _, k := range []string{"attempt_count", "duration_seconds", "elapsed_seconds", "update_duration_seconds", "total_duration_seconds"} {
			if v, ok := h[k]; ok {
				switch n := v.(type) {
				case int:
					if n >= 0 {
						summary[k] = n
					}
				case int64:
					if n >= 0 {
						summary[k] = n
					}
				case float64:
					if !math.IsNaN(n) && !math.IsInf(n, 0) && n >= 0 {
						summary[k] = n
					}
				}
			}
		}
		if summary["strategy"] == "runtime_native" {
			summary["scope"] = "runtime readiness only; business health not verified"
		} else {
			summary["scope"] = "configured readiness probe"
		}
		nativeAbsent := false
		if v, ok := h["native_health_absent"].(bool); ok && v {
			nativeAbsent = true
		} else if summary["strategy"] == "runtime_native" {
			if pd, ok := h["probe_diagnostics"].(map[string]any); ok {
				if hv, exists := pd["health"]; exists && hv == nil {
					nativeAbsent = true
				}
			}
		}
		summary["native_health_absent"] = nativeAbsent
		res["health_check"] = summary
	}
	return res
}

func ContextFor(event string, payload any, language string, tpl *Template, tzName string) map[string]any {
	locale := "en"
	if _, ok := Words[language]; ok {
		locale = language
	}
	words := Words[locale]
	labels := map[string]any{}
	for k, v := range words {
		labels[k] = v
	}
	if tpl != nil && tpl.Translations != nil {
		for k, v := range tpl.Translations[locale] {
			labels[k] = v
		}
	}
	evMap := map[string]any{}
	for i, ev := range Events {
		evMap[ev] = Titles[locale][i]
	}
	labels["events"] = evMap

	if !IsValidEvent(event) {
		event = "error"
	}
	category := event
	switch {
	case event == "new_release" || event == "republish":
		category = "release"
	case event == "executor_health_check_result":
		category = "health"
	case event == "executor_approval_required" || event == "executor_deployment_blocked":
		category = "deployment_admission"
	case strings.HasPrefix(event, "executor_run_"):
		category = "deployment"
	}
	tz := tzName
	if tz == "" {
		tz = "UTC"
	}
	ctx := map[string]any{
		"schema_version": 1,
		"event":          event,
		"category":       category,
		"locale":         locale,
		"timezone":       tz,
		"labels":         labels,
		"subject":        map[string]any{"name": "ReleaseTracker"},
		"result":         map[string]any{"status": "", "label": ""},
		"release":        nil,
		"services":       []map[string]any{},
		"service_count":  0,
		"health":         nil,
		"runtime":        "",
		"from_version":   "",
		"to_version":     "",
		"links":          map[string]any{"detail": nil},
		"safety":         []string{},
		"reason":         "",
		"timestamp":      "",
	}

	switch p := payload.(type) {
	case ReleasePayload:
		ctx["subject"] = map[string]any{"name": SafeText(p.TrackerName, 500)}
		isGit := discovery.IsGit(p.TrackerType)
		pubAt := ""
		if p.TrackerType != "container" {
			pubAt = FormatLocalizedTime(p.PublishedAt, tzName)
		}
		ctx["release"] = map[string]any{
			"version":      SafeText(p.Version, 500),
			"source":       SafeText(p.TrackerType, 500),
			"channel":      SafeText(p.ChannelName, 500),
			"published_at": pubAt,
			"digest":       SafeText(p.ArtifactDigest, 500),
			"notes":        SafeText(p.Body, 1500),
			"prerelease":   isGit && p.Prerelease,
		}
		if u := SafeURL(p.URL); u != nil {
			ctx["links"].(map[string]any)["detail"] = *u
		}
	case map[string]any:
		rawTS := p["finished_at"]
		if rawTS == nil || rawTS == "" {
			rawTS = p["timestamp"]
		}
		if rawTS != nil && rawTS != "" {
			ctx["timestamp"] = FormatLocalizedTime(rawTS, tzName)
		}
		if category == "error" || category == "deployment_admission" {
			r := p["reason"]
			if r == nil || r == "" {
				r = p["error"]
			}
			if r == nil || r == "" {
				r = p["message"]
			}
			ctx["reason"] = SafeText(r, 500)
		}
		safe := SanitizePayload(p)
		subj := p["executor_name"]
		if subj == nil || subj == "" {
			subj = p["tracker_name"]
		}
		if subj == nil || subj == "" {
			subj = p["name"]
		}
		if subj == nil || subj == "" {
			subj = "ReleaseTracker"
		}
		ctx["subject"] = map[string]any{"name": SafeText(subj, 500)}
		status, _ := safe["status"].(string)
		if status == "" {
			status = "unknown"
		}
		resLabel := words[status]
		if resLabel == "" {
			resLabel = words["unknown"]
		}
		ctx["result"] = map[string]any{"status": status, "label": resLabel}
		ctx["runtime"] = SafeText(safe["deployment_environment_type"], 500)
		ctx["from_version"] = SafeText(safe["from_version"], 500)
		ctx["to_version"] = SafeText(safe["to_version"], 500)

		var safety []string
		health, _ := safe["health_check"].(map[string]any)
		if health != nil {
			outKey, _ := health["outcome"].(string)
			outLabel := words[outKey]
			if outLabel == "" {
				outLabel = words["unknown"]
			}
			scopeLabel := words["scope"]
			if absent, _ := health["native_health_absent"].(bool); absent {
				scopeLabel = words["absent"]
			}
			hOut := map[string]any{}
			for k, v := range health {
				hOut[k] = v
			}
			hOut["outcome_label"] = outLabel
			hOut["scope_label"] = scopeLabel
			if el, ok := health["elapsed_seconds"]; ok {
				hOut["elapsed_seconds"] = el
			} else if du, ok := health["duration_seconds"]; ok {
				hOut["elapsed_seconds"] = du
			} else {
				hOut["elapsed_seconds"] = nil
			}
			ctx["health"] = hOut
			safety = append(safety, scopeLabel)
		} else if category == "deployment" {
			safety = append(safety, words["not_checked"])
		}

		changes, _ := safe["services"].([]map[string]any)
		var checks []map[string]any
		if health != nil {
			checks, _ = health["services"].([]map[string]any)
		}
		checkMap := map[string]map[string]any{}
		for _, row := range checks {
			if name, ok := row["service"].(string); ok {
				checkMap[name] = row
			}
		}
		var rows []map[string]any
		names := map[string]bool{}
		for _, row := range changes {
			merged := map[string]any{}
			for k, v := range row {
				merged[k] = v
			}
			if name, ok := row["service"].(string); ok {
				names[name] = true
				for k, v := range checkMap[name] {
					merged[k] = v
				}
			}
			rows = append(rows, merged)
		}
		for _, row := range checks {
			if name, ok := row["service"].(string); ok && !names[name] {
				rows = append(rows, row)
			}
		}
		isPassing := func(r map[string]any) bool {
			st, _ := r["status"].(string)
			return st == "healthy" || st == "success" || st == "skipped"
		}
		sort.SliceStable(rows, func(i, j int) bool {
			return !isPassing(rows[i]) && isPassing(rows[j])
		})
		ctx["service_count"] = len(rows)
		svcList := make([]map[string]any, 0, min(len(rows), 12))
		for i, row := range rows {
			if i >= 12 {
				break
			}
			stKey, _ := row["status"].(string)
			cl := words[stKey]
			if cl == "" {
				cl = words["unknown"]
			}
			mKey, _ := row["method"].(string)
			ml := words[mKey]
			if ml == "" {
				ml = words["unknown"]
			}
			svcList = append(svcList, map[string]any{
				"name":         SafeText(row["service"], 500),
				"from_display": SafeText(row["from_version"], 500),
				"to_display":   SafeText(row["to_version"], 500),
				"check_label":  cl,
				"method_label": ml,
			})
		}
		ctx["services"] = svcList
		if category == "deployment" || category == "health" {
			if status == "readiness_recovered" {
				ctx["result"].(map[string]any)["label"] = words["healthy"]
			} else if status == "readiness_recheck_failed" {
				ctx["result"].(map[string]any)["label"] = words["unhealthy"]
			}
			finalLabel := ctx["result"].(map[string]any)["label"].(string)
			prefixSafety := []string{words["result"] + ": " + finalLabel}
			if health != nil {
				prefixSafety = append(prefixSafety, words["verification"]+": "+ctx["health"].(map[string]any)["outcome_label"].(string))
			}
			safety = append(prefixSafety, safety...)
			if status == "failed" || status == "readiness_recheck_failed" || (health != nil && health["outcome"] != "healthy") {
				safety = append(safety, words["attention"])
			}
			if p["entity"] == "executor_health_recheck" {
				safety = append([]string{words["recheck"]}, safety...)
			}
		}
		ctx["safety"] = safety
	}
	return ctx
}

func SamplePayload(event, scenario string) any {
	if event == "new_release" || event == "republish" {
		tType := "github"
		var pubAt any = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		if scenario == "container" {
			tType = "container"
			pubAt = nil
		}
		return ReleasePayload{
			TrackerName:    "Sample tracker",
			Name:           "Sample release",
			Version:        "1.3.0",
			TagName:        "v1.3.0",
			TrackerType:    tType,
			Prerelease:     scenario == "container",
			PublishedAt:    pubAt,
			URL:            "https://example.test/releases/1.3.0",
			Body:           "Sample release notes",
			ArtifactDigest: "sha256:" + strings.Repeat("a", 64),
		}
	}
	if event == "test" {
		return map[string]any{"name": "Sample channel"}
	}
	if event == "error" {
		return map[string]any{"tracker_name": "Sample tracker", "error": "Upstream request failed"}
	}
	outcome := "healthy"
	if scenario == "timeout" {
		outcome = "timeout"
	} else if event == "executor_run_failed" {
		outcome = "unhealthy"
	}
	status := "success"
	if event == "executor_run_failed" {
		status = "failed"
	} else if event == "executor_run_skipped" {
		status = "skipped"
	}
	payload := map[string]any{
		"entity":                      "executor_run",
		"executor_name":               "Sample executor",
		"status":                      status,
		"deployment_environment_type": "ssh",
		"from_version":                "1.2.0",
		"to_version":                  "1.3.0",
	}
	count := 2
	if scenario == "many" {
		count = 20
	}
	if event != "executor_run_skipped" {
		svcs := make([]map[string]any, 0, count)
		for i := 1; i <= count; i++ {
			svcs = append(svcs, map[string]any{
				"service":      fmt.Sprintf("service-%d", i),
				"from_version": "registry.example.test/team/service-a:1.2.0",
				"to_version":   "registry.example.test/team/service-a:1.3.0",
				"status":       status,
			})
		}
		payload["services"] = svcs
	}
	if strings.HasPrefix(event, "executor_") && event != "executor_run_skipped" && scenario != "unchecked" {
		meth := "runtime_native"
		if scenario == "no_healthcheck" {
			meth = "runtime_state"
		}
		hSvcs := make([]map[string]any, 0, count)
		for i := 1; i <= count; i++ {
			hSvcs = append(hSvcs, map[string]any{
				"service": fmt.Sprintf("service-%d", i),
				"status":  outcome,
				"method":  meth,
			})
		}
		payload["health_check"] = map[string]any{
			"strategy":             "runtime_native",
			"performed":            true,
			"outcome":              outcome,
			"elapsed_seconds":      38,
			"native_health_absent": scenario == "no_healthcheck",
			"services":             hSvcs,
		}
	}
	return payload
}

func ValidateTemplate(ctx context.Context, r Renderer, tpl Template) error {
	var contexts []map[string]any
	for _, locale := range []string{"zh", "en"} {
		for _, ev := range Events {
			contexts = append(contexts, ContextFor(ev, SamplePayload(ev, "normal"), locale, &tpl, ""))
		}
	}
	for _, locale := range []string{"zh", "en"} {
		for _, sc := range []string{"timeout", "no_healthcheck", "unchecked", "many"} {
			contexts = append(contexts, ContextFor("executor_health_check_result", SamplePayload("executor_health_check_result", sc), locale, &tpl, ""))
		}
	}
	if _, err := r.RenderMany(ctx, tpl.Title, tpl.Body, contexts); err != nil {
		return &RenderFailure{Detail: err.Error()}
	}
	return nil
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	b := []byte(s)[:maxBytes]
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	return string(b)
}

type RenderedMessage struct {
	Title         string  `json:"title"`
	Body          string  `json:"body"`
	Content       string  `json:"content"`
	Locale        string  `json:"locale"`
	TemplateID    *int64  `json:"template_id"`
	Revision      int     `json:"revision"`
	FallbackError *string `json:"fallback_error"`
	Timezone      string  `json:"timezone"`
}

func FormatMessage(rendered rtpl.RenderedPair, ctxData map[string]any, channel string) (title, body, content string) {
	body = rendered.Body
	var safetyLines []string
	if rawSafety, ok := ctxData["safety"].([]string); ok {
		for _, line := range rawSafety {
			if line != "" && !strings.Contains(body, line) {
				safetyLines = append(safetyLines, line)
			}
		}
	}
	safety := strings.Join(safetyLines, "\n")
	locale, _ := ctxData["locale"].(string)
	if _, ok := Words[locale]; !ok {
		locale = "en"
	}
	var link string
	if links, ok := ctxData["links"].(map[string]any); ok {
		link, _ = links["detail"].(string)
	}
	tail := ""
	if safety != "" {
		tail += "\n\n" + safety
	}
	if link != "" {
		tail += fmt.Sprintf("\n\n[%s](%s)", Words[locale]["view_details"], link)
	}
	titleRunes := []rune(strings.ReplaceAll(rendered.Title, "\n", " "))
	if len(titleRunes) > 160 {
		titleRunes = titleRunes[:160]
	}
	title = string(titleRunes)
	budget := 20000
	if channel == "wecom" || channel == "discord" || channel == "telegram" {
		budget = 4096
	}
	head := "### " + title + "\n\n"
	available := budget - len(head+tail)
	if len(body) > available {
		cut := available - 3
		if cut < 0 {
			cut = 0
		}
		body = truncateUTF8Bytes(body, cut) + "…"
	}
	return title, body + tail, head + body + tail
}

func RenderNotification(ctx context.Context, r Renderer, event string, payload any, language string, tpl *Template, channel string, strict bool, detailURL string, tzName string) (RenderedMessage, error) {
	cur := Builtin()
	if tpl != nil {
		cur = *tpl
	}
	ctxData := ContextFor(event, payload, language, &cur, tzName)
	if detailURL != "" {
		if u := SafeURL(detailURL); u != nil {
			ctxData["links"].(map[string]any)["detail"] = *u
		} else {
			ctxData["links"].(map[string]any)["detail"] = nil
		}
	}
	var fallbackErr *string
	pairs, err := r.RenderMany(ctx, cur.Title, cur.Body, []map[string]any{ctxData})
	if err != nil {
		if strict {
			return RenderedMessage{}, &RenderFailure{Detail: err.Error()}
		}
		msg := err.Error()
		fallbackErr = &msg
		cur = Builtin()
		ctxData = ContextFor(event, payload, language, &cur, tzName)
		if detailURL != "" {
			if u := SafeURL(detailURL); u != nil {
				ctxData["links"].(map[string]any)["detail"] = *u
			} else {
				ctxData["links"].(map[string]any)["detail"] = nil
			}
		}
		pairs, err = r.RenderMany(ctx, cur.Title, cur.Body, []map[string]any{ctxData})
		if err != nil {
			return RenderedMessage{}, &RenderFailure{Detail: err.Error()}
		}
	}
	title, body, content := FormatMessage(pairs[0], ctxData, channel)
	rev := cur.Revision
	if rev <= 0 {
		rev = 1
	}
	tz, _ := ctxData["timezone"].(string)
	if tz == "" {
		tz = "UTC"
	}
	return RenderedMessage{
		Title:         title,
		Body:          body,
		Content:       content,
		Locale:        ctxData["locale"].(string),
		TemplateID:    cur.ID,
		Revision:      rev,
		FallbackError: fallbackErr,
		Timezone:      tz,
	}, nil
}
