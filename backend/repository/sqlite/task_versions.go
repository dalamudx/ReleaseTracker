package sqlite

import (
	"encoding/json"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend/domain/tasklist"
)

func taskVersionChanges(run, plan string) []tasklist.VersionChange {
	if run == "" && plan == "" {
		return nil
	}
	var history struct {
		From     string `json:"from_version"`
		To       string `json:"to_version"`
		SameTag  int    `json:"same_tag_update"`
		Services []struct {
			Service string `json:"service"`
			Status  string `json:"status"`
			From    string `json:"from_version"`
			To      string `json:"to_version"`
		} `json:"services"`
	}
	var summary struct {
		Diff    recovery.Diff `json:"configuration_diff"`
		Updates []struct {
			Service string `json:"service"`
			Tag     string `json:"tag"`
			Current string `json:"current_digest"`
			Target  string `json:"target_digest"`
		} `json:"same_tag_updates"`
	}
	if run != "" && json.Unmarshal([]byte(run), &history) != nil {
		return nil
	}
	if plan != "" && json.Unmarshal([]byte(plan), &summary) != nil {
		summary.Diff.Lines, summary.Updates = nil, nil
	}
	var changes []tasklist.VersionChange
	add := func(service, from, to string) {
		if from == "" || to == "" {
			return
		}
		change := tasklist.VersionChange{Service: service, From: from, To: to}
		if from == to {
			for _, update := range summary.Updates {
				if update.Service == service && (to == update.Tag || strings.HasSuffix(to, ":"+update.Tag)) && update.Target != "" {
					change.SameTag, change.CurrentDigest, change.TargetDigest = true, update.Current, update.Target
				}
			}
			// A run-wide marker cannot identify which member changed in a group.
			if !change.SameTag && (history.SameTag == 0 || len(history.Services) > 1) {
				return
			}
			change.SameTag = true
		}
		changes = append(changes, change)
	}
	if len(history.Services) > 0 || history.From != "" || history.To != "" {
		for _, s := range history.Services {
			if s.Status != "skipped" {
				add(s.Service, s.From, s.To)
			}
		}
		if len(history.Services) == 0 {
			add("", history.From, history.To)
		}
		return changes
	}
	// Until submission, only adjacent public removal/addition pairs describe a transition.
	for i, line := range summary.Diff.Lines {
		if i == 0 || line.Operation != "+" || line.Redacted {
			continue
		}
		old := summary.Diff.Lines[i-1]
		if old.Operation != "-" || old.Redacted || old.Path != line.Path {
			continue
		}
		var service, from, to string
		parts := strings.Split(line.Path, "/")
		switch {
		case line.Path == "/chart_version", line.Path == "/image", line.Path == "/create_config/image":
		case len(parts) == 3 && parts[1] == "images":
			service = parts[2]
		case len(parts) == 5 && parts[1] == "containers" && parts[3] == "create_config" && parts[4] == "image":
			service = parts[2]
		case len(parts) == 5 && strings.HasPrefix(line.Path, "/compose/services/") && parts[4] == "image",
			len(parts) == 7 && strings.HasPrefix(line.Path, "/spec/template/spec/") && (parts[4] == "containers" || parts[4] == "initContainers") && parts[6] == "image":
			service = parts[len(parts)-2]
		default:
			continue
		}
		if json.Unmarshal([]byte(old.Value), &from) == nil && json.Unmarshal([]byte(line.Value), &to) == nil {
			add(service, from, to)
		}
	}
	for _, update := range summary.Updates {
		add(update.Service, update.Tag, update.Tag)
	}
	return changes
}
