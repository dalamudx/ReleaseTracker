package notifications

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/outboundhttp"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/templates"
)

var (
	ErrUnsupportedType = errors.New("Unsupported notifier type")
	ErrNotFound        = errors.New("Notifier not found")
	ErrNameExists      = errors.New("Notifier name already exists")
	ErrInvalidInput    = errors.New("Invalid notifier request")
)

type Notifier struct {
	ID          int64    `json:"id"`
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	URL         string   `json:"url"`
	Events      []string `json:"events"`
	Enabled     bool     `json:"enabled"`
	Language    string   `json:"language"`
	TemplateID  *int64   `json:"template_id"`
	Description *string  `json:"description"`
	CreatedAt   string   `json:"created_at"`
	UpdatedAt   string   `json:"updated_at"`
}

type CreateInput struct {
	Name        string
	Type        string
	URL         string
	Events      []string
	Enabled     bool
	Language    string
	Description *string
	TemplateID  *int64
}

type UpdateInput struct {
	HasName        bool
	Name           string
	HasType        bool
	Type           string
	HasURL         bool
	URL            string
	HasEvents      bool
	Events         []string
	HasEnabled     bool
	Enabled        bool
	HasLanguage    bool
	Language       string
	HasDescription bool
	Description    *string
	HasTemplateID  bool
	TemplateID     *int64
}

var SupportedTypes = map[string]bool{
	"webhook":  true,
	"wecom":    true,
	"feishu":   true,
	"dingtalk": true,
	"discord":  true,
	"slack":    true,
	"telegram": true,
}

func NormalizeType(raw string) (string, error) {
	t := strings.ToLower(strings.TrimSpace(raw))
	if t == "" {
		t = "webhook"
	}
	if !SupportedTypes[t] {
		return "", ErrUnsupportedType
	}
	return t, nil
}

func NormalizeLanguage(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "zh":
		return "zh"
	default:
		return "en"
	}
}

// Sender performs a single protected HTTP POST with JSON payload.
type Sender interface {
	PostJSON(ctx context.Context, rawURL string, body []byte) (outboundhttp.Response, error)
}

type Deliverer struct {
	Sender   Sender
	Renderer templates.Renderer
	Sleep    func(context.Context, time.Duration) error
}

func defaultSleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (d Deliverer) sleep(ctx context.Context, dur time.Duration) error {
	if d.Sleep != nil {
		return d.Sleep(ctx, dur)
	}
	return defaultSleep(ctx, dur)
}

var webhookTranslations = map[string]map[string]string{
	"en": {
		"executor":              "Executor",
		"tracker":               "Tracker",
		"runtime":               "Deployment environment type",
		"result":                "Result",
		"from_version":          "From Version",
		"to_version":            "To Version",
		"run_id":                "Run ID",
		"executor_run_title":    "Executor run %s",
		"no_executor_message":   "No executor message",
		"event_footer":          "Event: %s",
		"tag":                   "Tag",
		"channel":               "Channel",
		"published":             "Published",
		"no_release_notes":      "No release notes",
		"prerelease":            "Pre-release",
		"notification_received": "Notification received",
		"event_new_release":     "New Release",
		"event_republish":       "Republish",
		"status_success":        "success",
		"status_failed":         "failed",
		"status_skipped":        "skipped",
	},
	"zh": {
		"executor":              "执行器",
		"tracker":               "追踪器",
		"runtime":               "部署环境类型",
		"result":                "结果",
		"from_version":          "原版本",
		"to_version":            "目标版本",
		"run_id":                "运行 ID",
		"executor_run_title":    "执行器运行%s",
		"no_executor_message":   "没有执行器消息",
		"event_footer":          "事件：%s",
		"tag":                   "标签",
		"channel":               "渠道",
		"published":             "发布时间",
		"no_release_notes":      "暂无发布说明",
		"prerelease":            "预发布",
		"notification_received": "收到通知",
		"event_new_release":     "新版本发布",
		"event_republish":       "重新发布",
		"status_success":        "成功",
		"status_failed":         "失败",
		"status_skipped":        "跳过",
	},
}

func translatedEvent(event string, labels map[string]string) string {
	if v, ok := labels["event_"+event]; ok {
		return v
	}
	parts := strings.Split(event, "_")
	for i, p := range parts {
		if len(p) > 0 {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, " ")
}

func translatedStatus(status string, labels map[string]string) string {
	if status == "readiness_recovered" || status == "readiness_recheck_failed" {
		if labels["executor"] == "执行器" {
			if status == "readiness_recovered" {
				return "重新核验通过"
			}
			return "重新核验未通过"
		}
		if status == "readiness_recovered" {
			return "Readiness recheck passed"
		}
		return "Readiness recheck did not pass"
	}
	if v, ok := labels["status_"+status]; ok {
		return v
	}
	return status
}

func buildGenericWebhookPayload(event string, payload any, lang string, tzName string) map[string]any {
	lang = NormalizeLanguage(lang)
	labels := webhookTranslations[lang]

	if rel, ok := payload.(templates.ReleasePayload); ok {
		msg := fmt.Sprintf("[%s] %s: %s", rel.TrackerName, translatedEvent(event, labels), rel.Version)
		if rel.Prerelease {
			msg += fmt.Sprintf(" (%s)", labels["prerelease"])
		}
		var pubDisplay any
		var ts any
		if rel.PublishedAt != nil && rel.PublishedAt != "" {
			if t, ok := rel.PublishedAt.(time.Time); ok {
				iso := t.Format("2006-01-02T15:04:05-07:00")
				if t.Nanosecond() != 0 {
					iso = t.Format("2006-01-02T15:04:05.000000-07:00")
				}
				ts = iso
				if tzName != "" {
					pubDisplay = templates.FormatLocalizedTime(rel.PublishedAt, tzName)
				} else {
					pubDisplay = iso
				}
			} else {
				ts = fmt.Sprint(rel.PublishedAt)
				if tzName != "" {
					pubDisplay = templates.FormatLocalizedTime(rel.PublishedAt, tzName)
				} else {
					pubDisplay = ts
				}
			}
		}
		desc := labels["no_release_notes"]
		if rel.Body != "" {
			runes := []rune(rel.Body)
			if len(runes) > 2000 {
				runes = runes[:2000]
			}
			desc = string(runes)
		}
		ch := rel.ChannelName
		if ch == "" {
			ch = "N/A"
		}
		color := 5763719
		if rel.Prerelease {
			color = 15258703
		}
		return map[string]any{
			"event":   event,
			"tracker": rel.TrackerName,
			"version": rel.Version,
			"content": msg,
			"text":    msg,
			"embeds": []any{
				map[string]any{
					"title":       fmt.Sprintf("%s %s", rel.TrackerName, rel.Version),
					"description": desc,
					"url":         rel.URL,
					"color":       color,
					"fields": []any{
						map[string]any{"name": labels["tag"], "value": rel.TagName, "inline": true},
						map[string]any{"name": labels["channel"], "value": ch, "inline": true},
						map[string]any{"name": labels["published"], "value": pubDisplay, "inline": true},
					},
					"footer":    map[string]any{"text": fmt.Sprintf(labels["event_footer"], event)},
					"timestamp": ts,
				},
			},
		}
	}

	if m, ok := payload.(map[string]any); ok {
		if ent, _ := m["entity"].(string); ent == "executor_run" || ent == "executor_health_recheck" {
			return buildExecutorWebhookPayload(event, m, labels)
		}
		msg := fmt.Sprintf("[%s] %s", event, labels["notification_received"])
		if supplied, ok := m["message"].(string); ok && supplied != "" {
			msg = supplied
		}
		return map[string]any{
			"event":   event,
			"message": msg,
			"content": msg,
			"text":    msg,
			"data":    m,
		}
	}

	msg := fmt.Sprintf("[%s] %s", event, labels["notification_received"])
	return map[string]any{
		"event":   event,
		"message": msg,
		"content": msg,
		"text":    msg,
		"data":    payload,
	}
}

func buildExecutorWebhookPayload(event string, payload map[string]any, labels map[string]string) map[string]any {
	execName, _ := payload["executor_name"].(string)
	if execName == "" {
		execName = "unknown executor"
	}
	trackerName, _ := payload["tracker_name"].(string)
	if trackerName == "" {
		trackerName = "unknown tracker"
	}
	deploymentEnvironmentType, _ := payload["deployment_environment_type"].(string)
	if deploymentEnvironmentType == "" {
		deploymentEnvironmentType = "unknown"
	}
	status, _ := payload["status"].(string)
	if status == "" {
		status = strings.TrimPrefix(event, "executor_run_")
	}
	statusLabel := translatedStatus(status, labels)
	safe := templates.SanitizePayload(payload)
	health, _ := safe["health_check"].(map[string]any)

	msg := fmt.Sprintf("[Executor:%s]", execName)
	if health != nil {
		msg += " " + statusLabel
	}
	fromVer := "N/A"
	if v, ok := payload["from_version"]; ok && v != nil && fmt.Sprint(v) != "" {
		fromVer = fmt.Sprint(v)
	}
	toVer := "N/A"
	if v, ok := payload["to_version"]; ok && v != nil && fmt.Sprint(v) != "" {
		toVer = fmt.Sprint(v)
	}
	fields := []any{
		map[string]any{"name": labels["executor"], "value": execName, "inline": true},
		map[string]any{"name": labels["tracker"], "value": trackerName, "inline": true},
		map[string]any{"name": labels["runtime"], "value": deploymentEnvironmentType, "inline": true},
		map[string]any{"name": labels["result"], "value": statusLabel, "inline": true},
		map[string]any{"name": labels["from_version"], "value": fromVer, "inline": false},
		map[string]any{"name": labels["to_version"], "value": toVer, "inline": false},
	}
	if payload["run_id"] != nil {
		fields = append(fields, map[string]any{"name": labels["run_id"], "value": fmt.Sprint(payload["run_id"]), "inline": true})
	}
	color := 9807270
	switch status {
	case "success":
		color = 5763719
	case "failed":
		color = 15548997
	}
	title := fmt.Sprintf(labels["executor_run_title"], statusLabel)
	if event == "executor_health_check_result" {
		if labels["executor"] == "执行器" {
			title = "执行器健康检查结果"
		} else {
			title = "Executor readiness check result"
		}
	}
	desc := labels["no_executor_message"]
	if v, ok := payload["message"].(string); ok && v != "" {
		desc = v
	}
	var ts any
	if payload["finished_at"] != nil {
		ts = payload["finished_at"]
	} else if payload["started_at"] != nil {
		ts = payload["started_at"]
	}
	return map[string]any{
		"event":  event,
		"entity": "executor_run",
		"executor": map[string]any{
			"id":                          payload["executor_id"],
			"name":                        execName,
			"tracker":                     trackerName,
			"deployment_environment_type": deploymentEnvironmentType,
		},
		"run": map[string]any{
			"id":           payload["run_id"],
			"status":       status,
			"started_at":   payload["started_at"],
			"finished_at":  payload["finished_at"],
			"from_version": payload["from_version"],
			"to_version":   payload["to_version"],
			"message":      payload["message"],
		},
		"health_check": health,
		"message":      msg,
		"content":      msg,
		"text":         msg,
		"embeds": []any{
			map[string]any{
				"title":       title,
				"description": desc,
				"color":       color,
				"fields":      fields,
				"footer":      map[string]any{"text": fmt.Sprintf(labels["event_footer"], event)},
				"timestamp":   ts,
			},
		},
	}
}

func (d Deliverer) Prepare(ctx context.Context, notifier Notifier, event string, payload any, tpl *templates.Template, detailURL string, tzName string) (map[string]any, error) {
	if m, ok := payload.(map[string]any); ok {
		if prep, ok := m["_prepared_notification"].(map[string]any); ok && prep != nil {
			return prep, nil
		}
	}
	generic := buildGenericWebhookPayload(event, payload, notifier.Language, tzName)
	if tpl == nil {
		return generic, nil
	}
	if d.Renderer == nil {
		return nil, errors.New("template renderer unavailable")
	}
	rendered, err := templates.RenderNotification(ctx, d.Renderer, event, payload, notifier.Language, tpl, notifier.Type, false, detailURL, tzName)
	if err != nil {
		return nil, err
	}
	generic["content"] = rendered.Content
	generic["text"] = rendered.Content
	generic["message"] = rendered.Content
	embed := map[string]any{}
	if embeds, ok := generic["embeds"].([]any); ok && len(embeds) > 0 {
		if existing, ok := embeds[0].(map[string]any); ok {
			for k, v := range existing {
				embed[k] = v
			}
		}
	}
	embed["title"] = rendered.Title
	embed["description"] = rendered.Body
	embed["fields"] = []any{}
	generic["embeds"] = []any{embed}
	generic["template"] = map[string]any{
		"template_id":    rendered.TemplateID,
		"revision":       rendered.Revision,
		"locale":         rendered.Locale,
		"fallback_error": rendered.FallbackError,
	}
	generic["_rendered_markdown"] = rendered.Content
	return generic, nil
}

func truncateRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes])
}

func firstEmbed(generic map[string]any) map[string]any {
	if embeds, ok := generic["embeds"].([]any); ok && len(embeds) > 0 {
		if m, ok := embeds[0].(map[string]any); ok {
			return m
		}
	}
	return map[string]any{}
}

func extractContentTitleURL(generic map[string]any) (content, title, detailURL string) {
	if s, ok := generic["_rendered_markdown"].(string); ok && s != "" {
		content = s
	} else if s, ok := generic["content"].(string); ok {
		content = s
	}
	embed := firstEmbed(generic)
	if s, ok := embed["title"].(string); ok && s != "" {
		title = s
	} else if s, ok := generic["tracker"].(string); ok && s != "" {
		title = s
	} else {
		title = "ReleaseTracker"
	}
	if s, ok := embed["url"].(string); ok {
		detailURL = s
	}
	return content, title, detailURL
}

var (
	mdH3RE = regexp.MustCompile("(?m)^###\\s+(.+)$")
	mdH2RE = regexp.MustCompile("(?m)^##\\s+(.+)$")
	mdH1RE = regexp.MustCompile("(?m)^#\\s+(.+)$")
)

func buildProviderPayload(notifier Notifier, event string, generic map[string]any) map[string]any {
	content, title, detailURL := extractContentTitleURL(generic)
	viewText := "View details"
	if NormalizeLanguage(notifier.Language) == "zh" {
		viewText = "查看详情"
	}
	switch notifier.Type {
	case "wecom":
		return map[string]any{
			"msgtype":  "markdown",
			"markdown": map[string]any{"content": content},
		}
	case "feishu":
		headerColor := "blue"
		switch {
		case strings.Contains(event, "success") || strings.Contains(event, "new_release"):
			headerColor = "green"
		case strings.Contains(event, "failed") || strings.Contains(event, "error") || strings.Contains(event, "blocked"):
			headerColor = "red"
		case strings.Contains(event, "approval") || strings.Contains(event, "warning"):
			headerColor = "orange"
		}
		elements := []any{
			map[string]any{"tag": "markdown", "content": truncateRunes(content, 20000)},
		}
		if detailURL != "" {
			elements = append(elements, map[string]any{
				"tag": "action",
				"actions": []any{
					map[string]any{
						"tag":  "button",
						"text": map[string]any{"tag": "plain_text", "content": viewText},
						"type": "primary",
						"url":  detailURL,
					},
				},
			})
		}
		return map[string]any{
			"msg_type": "interactive",
			"card": map[string]any{
				"header": map[string]any{
					"title":    map[string]any{"tag": "plain_text", "content": truncateRunes(title, 100)},
					"template": headerColor,
				},
				"elements": elements,
			},
		}
	case "dingtalk":
		text := content
		if !strings.HasPrefix(text, "#") {
			text = fmt.Sprintf("### %s\n\n%s", title, text)
		}
		if detailURL != "" && !strings.Contains(text, detailURL) {
			text += fmt.Sprintf("\n\n[%s](%s)", viewText, detailURL)
		}
		return map[string]any{
			"msgtype": "markdown",
			"markdown": map[string]any{
				"title": truncateRunes(title, 120),
				"text":  truncateRunes(text, 20000),
			},
		}
	case "discord":
		embed := firstEmbed(generic)
		color := 5793266
		switch {
		case strings.Contains(event, "success") || strings.Contains(event, "new_release"):
			color = 5763719
		case strings.Contains(event, "failed") || strings.Contains(event, "error") || strings.Contains(event, "blocked"):
			color = 15548997
		case strings.Contains(event, "approval") || strings.Contains(event, "warning"):
			color = 15105570
		}
		de := map[string]any{
			"title":       truncateRunes(title, 256),
			"description": truncateRunes(content, 4096),
			"color":       color,
		}
		if detailURL != "" {
			de["url"] = detailURL
		}
		if f, ok := embed["fields"].([]any); ok && len(f) > 0 {
			if len(f) > 25 {
				f = f[:25]
			}
			de["fields"] = f
		}
		if footer, ok := embed["footer"]; ok && footer != nil {
			de["footer"] = footer
		}
		return map[string]any{"embeds": []any{de}}
	case "slack":
		text := content
		if !strings.HasPrefix(text, "#") {
			text = fmt.Sprintf("*%s*\n\n%s", title, text)
		}
		if detailURL != "" && !strings.Contains(text, detailURL) {
			text += fmt.Sprintf("\n\n<%s|%s>", detailURL, viewText)
		}
		return map[string]any{"text": truncateRunes(text, 40000)}
	case "telegram":
		text := content
		if !strings.HasPrefix(text, "#") && !strings.HasPrefix(text, "*") {
			text = fmt.Sprintf("*%s*\n\n%s", title, text)
		}
		text = mdH3RE.ReplaceAllString(text, "*$1*")
		text = mdH2RE.ReplaceAllString(text, "*$1*")
		text = mdH1RE.ReplaceAllString(text, "*$1*")
		if detailURL != "" && !strings.Contains(text, detailURL) {
			text += fmt.Sprintf("\n\n[%s](%s)", viewText, detailURL)
		}
		out := map[string]any{
			"text":                     truncateRunes(text, 4096),
			"parse_mode":               "Markdown",
			"disable_web_page_preview": false,
		}
		if parsed, err := url.Parse(notifier.URL); err == nil {
			q := parsed.Query()
			if cid := q.Get("chat_id"); cid != "" {
				out["chat_id"] = cid
			}
			if tid := q.Get("message_thread_id"); tid != "" {
				if n, err := strconv.Atoi(tid); err == nil {
					out["message_thread_id"] = n
				}
			}
		}
		return out
	default:
		out := map[string]any{}
		for k, v := range generic {
			if !strings.HasPrefix(k, "_") {
				out[k] = v
			}
		}
		return out
	}
}

func validateProviderResponse(notifierType string, resp outboundhttp.Response) bool {
	if resp.Status < 200 || resp.Status >= 300 {
		return false
	}
	switch notifierType {
	case "wecom":
		var data map[string]any
		if json.Unmarshal(resp.Body, &data) != nil || data == nil {
			return false
		}
		code, ok := data["errcode"].(float64)
		return ok && code == 0
	case "feishu":
		var data map[string]any
		if json.Unmarshal(resp.Body, &data) != nil || data == nil {
			return false
		}
		var raw any
		if v, ok := data["code"]; ok {
			raw = v
		} else if v, ok := data["StatusCode"]; ok {
			raw = v
		}
		if raw == nil {
			return true
		}
		code, ok := raw.(float64)
		return ok && code == 0
	case "dingtalk":
		var data map[string]any
		if json.Unmarshal(resp.Body, &data) != nil || data == nil {
			return false
		}
		raw, exists := data["errcode"]
		if !exists || raw == nil {
			return true
		}
		code, ok := raw.(float64)
		return ok && code == 0
	case "telegram":
		var data map[string]any
		if json.Unmarshal(resp.Body, &data) != nil || data == nil {
			return false
		}
		okVal, _ := data["ok"].(bool)
		return okVal
	default:
		return true
	}
}

func parse429Wait(resp outboundhttp.Response) time.Duration {
	wait := 1.0
	if ra := strings.TrimSpace(resp.RetryAfter); ra != "" {
		if f, err := strconv.ParseFloat(ra, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f >= 0 {
			wait = f
		}
	} else {
		var data map[string]any
		if json.Unmarshal(resp.Body, &data) == nil && data != nil {
			if raw, ok := data["retry_after"].(float64); ok && !math.IsNaN(raw) && !math.IsInf(raw, 0) && raw >= 0 {
				if raw > 60 {
					wait = raw / 1000.0
				} else {
					wait = raw
				}
			}
		}
	}
	wait = math.Min(wait+0.5, 30.0)
	return time.Duration(wait * float64(time.Second))
}

// SendPayload posts the provider-formatted JSON payload with bounded 429 and transient error retries.
func (d Deliverer) SendPayload(ctx context.Context, notifier Notifier, payload map[string]any) (bool, error) {
	if d.Sender == nil {
		return false, errors.New("outbound sender unavailable")
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		return false, err
	}
	body := bytes.TrimRight(buf.Bytes(), "\n")

	for attempt := 0; attempt < 4; attempt++ {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		resp, err := d.Sender.PostJSON(ctx, notifier.URL, body)
		if err != nil {
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			// Policy/destination/redirect rejections are terminal (do not retry).
			if errors.Is(err, outboundhttp.ErrDestination) || errors.Is(err, outboundhttp.ErrRedirect) {
				return false, nil
			}
			if attempt < 3 {
				wait := time.Duration(1<<attempt) * time.Second
				if sErr := d.sleep(ctx, wait); sErr != nil {
					return false, sErr
				}
				continue
			}
			return false, nil
		}
		if resp.Status == 429 {
			if attempt >= 3 {
				return false, nil
			}
			if sErr := d.sleep(ctx, parse429Wait(resp)); sErr != nil {
				return false, sErr
			}
			continue
		}
		if resp.Status < 200 || resp.Status >= 300 {
			return false, nil
		}
		return validateProviderResponse(notifier.Type, resp), nil
	}
	return false, nil
}

// Notify prepares and sends one notification for the given notifier and event.
func (d Deliverer) Notify(ctx context.Context, notifier Notifier, event string, payload any, tpl *templates.Template, detailURL string, tzName string) (bool, error) {
	if !slices.Contains(notifier.Events, event) {
		return false, nil
	}
	generic, err := d.Prepare(ctx, notifier, event, payload, tpl, detailURL, tzName)
	if err != nil {
		return false, err
	}
	wire := buildProviderPayload(notifier, event, generic)
	return d.SendPayload(ctx, notifier, wire)
}

func SelectNotificationEvent(notifier Notifier, payload map[string]any, notifyHealthResult bool) string {
	if !notifier.Enabled || !SupportedTypes[notifier.Type] {
		return ""
	}
	status, _ := payload["status"].(string)
	var event string
	switch status {
	case "success":
		event = "executor_run_success"
	case "failed":
		event = "executor_run_failed"
	case "skipped":
		event = "executor_run_skipped"
	}
	if event != "" && slices.Contains(notifier.Events, event) {
		return event
	}
	if notifyHealthResult && healthPerformed(payload) && slices.Contains(notifier.Events, "executor_health_check_result") {
		return "executor_health_check_result"
	}
	return ""
}

func healthPerformed(payload map[string]any) bool {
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

func NotificationResultKey(payload map[string]any) string {
	status, _ := payload["status"].(string)
	if status == "" {
		status = "unknown"
	}
	outcome := "not_performed"
	if h, ok := payload["health_check"].(map[string]any); ok && h != nil {
		if o, ok := h["outcome"].(string); ok && o != "" {
			outcome = o
		}
	}
	return status + ":" + outcome
}
