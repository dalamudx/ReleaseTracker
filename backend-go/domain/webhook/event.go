package webhook

import (
	"encoding/json"
	"net/url"
	"strings"
)

type Object = map[string]any

func obj(o Object, k string) Object { v, _ := o[k].(map[string]any); return v }
func text(o Object, k string) string {
	switch v := o[k].(type) {
	case string:
		return v
	case json.Number:
		return string(v)
	}
	return ""
}

type Event struct {
	Kind, Action, Branch, Workflow, Ref, RunID string
	Repo                                       Object
}

func (v Event) Summary() map[string]string {
	m := map[string]string{"kind": v.Kind, "action": v.Action, "branch": v.Branch, "workflow": v.Workflow, "ref": v.Ref, "run_id": v.RunID}
	for k, s := range m {
		r := []rune(s)
		if len(r) > 200 {
			m[k] = string(r[:200])
		}
	}
	return m
}
func EventFrom(provider string, header func(string) string, p Object) Event {
	a := text(p, "action")
	e := Event{Kind: "ignored", Action: a, Repo: obj(p, "repository")}
	name := header("X-" + provider + "-Event")
	if provider == "gitlab" {
		e.Repo = obj(p, "project")
		v := obj(p, "object_attributes")
		if name == "Release Hook" && a == "create" {
			e.Kind, e.Action, e.Ref = "release", "published", text(p, "tag")
		} else if name == "Pipeline Hook" && v["status"] == "success" {
			e.Kind, e.Action, e.Workflow, e.Ref, e.RunID = "workflow", "success", text(v, "name"), text(v, "ref"), text(v, "id")
			if v["tag"] != true && text(v, "tag") == "" {
				e.Branch = e.Ref
			}
		}
		return e
	}
	if provider == "forgejo" && name == "" {
		name = header("X-Gitea-Event")
	}
	if name == "ping" {
		e.Kind = "ping"
		return e
	}
	forge := provider == "forgejo" || provider == "gitea"
	rel := obj(p, "release")
	if name == "release" && (a == "published" || forge && (a == "created" || a == "updated")) && rel["draft"] != true {
		e.Kind, e.Ref = "release", text(rel, "tag_name")
		return e
	}
	if forge && (name == "action_run" || name == "action_run_success" || name == "action_run_recover") {
		r := obj(p, "run")
		if (a == "success" || a == "recover" || a == "completed") && (r["status"] == nil || r["status"] == "success") {
			e.Kind, e.Action, e.Repo, e.Workflow, e.RunID = "workflow", "success", obj(r, "repository"), text(r, "workflow_id"), text(r, "id")
			e.Ref, e.Branch = actionRef(r)
			return e
		}
	}
	r := obj(p, "workflow_run")
	if name == "workflow_run" && a == "completed" && r["conclusion"] == "success" && r["status"] == "completed" {
		e.Kind, e.Action, e.Branch, e.Workflow, e.RunID = "workflow", "success", text(r, "head_branch"), text(r, "path"), text(r, "id")
		e.Ref = e.Branch
		if e.Workflow == "" {
			e.Workflow = text(obj(p, "workflow"), "path")
		}
	}
	return e
}
func actionRef(r Object) (string, string) {
	d := text(r, "ref")
	fallback := d
	if fallback == "" {
		fallback = text(r, "prettyref")
	}
	var t Object
	switch raw := r["event_payload"].(type) {
	case string:
		if json.Unmarshal([]byte(raw), &t) != nil {
			return fallback, ""
		}
	case Object:
		t = raw
	case nil:
	default:
		return fallback, ""
	}
	o, k := text(t, "ref"), text(t, "ref_type")
	if o != "" && !strings.HasPrefix(o, "refs/") {
		if k == "branch" {
			o = "refs/heads/" + o
		} else if k == "tag" {
			o = "refs/tags/" + o
		}
	}
	ref := fallback
	if !strings.HasPrefix(d, "refs/") && o != "" {
		ref = o
	}
	_, pr := t["pull_request"]
	if r["is_fork_pull_request"] == true || strings.HasPrefix(text(r, "event"), "pull_request") || strings.HasPrefix(text(r, "trigger_event"), "pull_request") || pr || k == "tag" {
		return ref, ""
	}
	branch := ""
	for _, s := range []string{d, o} {
		if strings.HasPrefix(s, "refs/") {
			if !strings.HasPrefix(s, "refs/heads/") {
				return ref, ""
			}
			branch = strings.TrimPrefix(s, "refs/heads/")
		}
	}
	if branch == "" {
		return ref, ""
	}
	for _, s := range []string{d, o} {
		if s != "" && strings.TrimPrefix(s, "refs/heads/") != branch {
			return ref, ""
		}
	}
	return "refs/heads/" + branch, branch
}

func RepositoryMatches(provider, instance, repo string, r Object) bool {
	key := "html_url"
	if provider == "gitlab" {
		key = "web_url"
	}
	raw := text(r, key)
	if instance == "" {
		instance = map[string]string{"github": "https://github.com", "gitlab": "https://gitlab.com", "gitea": "https://gitea.com", "forgejo": "https://gitea.com"}[provider]
	}
	base, err := url.Parse(instance)
	if err != nil || base.Host == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || base.User != nil || (u.Scheme != "https" && u.Scheme != "http") || !strings.EqualFold(u.Host, base.Host) {
		return false
	}
	if provider == "gitlab" && repo != "" && strings.Trim(repo, "0123456789") == "" {
		return text(r, "id") == repo
	}
	return repo != "" && strings.EqualFold(strings.TrimSuffix(strings.TrimRight(u.Path, "/"), ".git"), strings.TrimRight(base.Path, "/")+"/"+strings.Trim(repo, "/"))
}
