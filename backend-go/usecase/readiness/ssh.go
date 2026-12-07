package readiness

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
)

func object(v any) Object { m, _ := v.(Object); return m }
func records(v any) []any { r, _ := v.([]any); return r }
func text(v any) string   { s, _ := v.(string); return s }
func nativeInteger(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case json.Number:
		x, e := n.Int64()
		return x, e == nil
	case float64: // JSON decoded without UseNumber; real native counts are integers.
		x, e := strconv.ParseInt(strconv.FormatFloat(n, 'f', -1, 64), 10, 64)
		return x, e == nil
	}
	return 0, false
}
func nativeResult(status, message string, rows []any) Object {
	if rows == nil {
		rows = []any{}
	}
	var msg any
	if message != "" {
		msg = message
	}
	return Object{"outcome": status, "services": rows, "message": msg}
}
func nativeService(name, status, message string) Object {
	method := "runtime_native"
	if message == "Running; no healthcheck configured" {
		method = "runtime_state"
	}
	return Object{"service": name, "status": status, "message": message, "method": method}
}
func health(c Object) any {
	s := object(c["state"])
	h := object(s["Health"])
	if len(h) == 0 {
		h = object(s["Healthcheck"])
	}
	return h["Status"]
}

func containerStatus(current, submitted []any, image string, count int64) (string, string) {
	if len(submitted) == 0 || image == "" || count == 0 {
		return "unknown", "submitted container identity or replica count missing"
	}
	if int64(len(current)) != count || int64(len(submitted)) != count {
		return "pending", "not all expected replicas present"
	}
	previous := map[string]Object{}
	for _, v := range submitted {
		c := object(v)
		id, ok := c["id"].(string)
		if !ok || text(c["image_id"]) == "" {
			return "unknown", "submitted immutable container/image identity missing"
		}
		previous[id] = c
	}
	for _, v := range current {
		c := object(v)
		old := previous[text(c["id"])]
		if old == nil || text(c["image_id"]) != text(old["image_id"]) {
			return "superseded", "container identity changed after submission"
		}
		if text(c["image"]) != image {
			return "pending", "container is not running the expected image"
		}
		s := object(c["state"])
		h := health(c)
		if h == "unhealthy" || s["Dead"] == true || s["Status"] == "dead" || s["Status"] == "exited" {
			return "unhealthy", "target container unhealthy or stopped"
		}
		if s["Running"] != true || h == "starting" {
			return "pending", "target container not ready"
		}
		if h != nil && h != "healthy" {
			return "unknown", "unrecognized native health status"
		}
		if h == nil {
			if c["healthcheck_configured"] == true {
				return "pending", "configured healthcheck has not reported status"
			}
			before, ok := nativeInteger(old["restart_count"])
			now, valid := nativeInteger(c["restart_count"])
			if ok && valid && now > before {
				return "unhealthy", "target container restarted after submission"
			}
		}
	}
	for _, v := range current {
		if h := health(object(v)); h == nil || h == "" {
			return "healthy", "Running; no healthcheck configured"
		}
	}
	return "healthy", "all target replicas running with native health"
}

// DockerContainerResult compares a read-only native row with the candidate verified at handoff.
func DockerContainerResult(row, verification Object, image string) Object {
	submitted := records(object(object(verification["target"])["containers"])["container"])
	status, msg := containerStatus([]any{row}, submitted, image, 1)
	return nativeResult(status, msg, []any{nativeService("container", status, msg)})
}

// DockerComposeResult evaluates only saved candidate IDs; discovery cannot enroll replacements.
func DockerComposeResult(current, verification Object) Object {
	ctx := object(verification["readiness_context"])
	expected, immutable, counts := Object{}, Object{}, Object{}
	for _, raw := range records(ctx["members"]) {
		m := object(raw)
		s := text(m["service"])
		expected[s] = m["target"]
		n, _ := counts[s].(int)
		counts[s] = n + 1
	}
	for s, v := range object(object(verification["target"])["containers"]) {
		rows := records(v)
		if len(rows) > 0 {
			immutable[s] = object(rows[0])["image_id"]
		}
	}
	return containerResults(current, verification, expected, immutable, counts, nil, false)
}

// SSHNativeResult only observes. Enrolled identities must be persisted before a later probe can report success.
func SSHNativeResult(current, verification Object) Object {
	context := object(verification["readiness_context"])
	expected := object(context["targets"])
	immutable := object(context["expected"])
	counts := object(context["counts"])
	if len(expected) == 0 || len(immutable) == 0 || len(counts) == 0 {
		return nativeResult("unknown", "SSH immutable image/replica evidence missing", nil)
	}
	for name, image := range expected {
		if object(current["images"])[name] != image {
			return nativeResult("superseded", "SSH project target images changed", nil)
		}
	}
	return containerResults(current, verification, expected, immutable, counts, nil, false)
}

// StackNativeResult checks replacements against the approved task's ownership labels and independently verified image IDs.
func StackNativeResult(current, verification, expected, immutable, owner Object) Object {
	if current["kind"] != "portainer_stack" || len(expected) == 0 {
		return nativeResult("unknown", "native readiness observation unavailable", nil)
	}
	for _, key := range []string{"managed-by", "target-id", "schema", "deployment-id"} {
		if text(owner["releasetracker.io/"+key]) == "" {
			owner = nil
			break
		}
	}
	return containerResults(current, verification, expected, immutable, object(object(verification["readiness_context"])["counts"]), owner, true)
}

func containerResults(current, verification, expected, immutable, counts, owner Object, stack bool) Object {
	target := object(verification["target"])
	baseline := object(verification["baseline"])
	groups := object(current["containers"])
	enrolled := maps.Clone(object(target["containers"]))
	if enrolled == nil {
		enrolled = Object{}
	}
	rows := []any{}
	changed := false
	for _, name := range slices.Sorted(maps.Keys(expected)) {
		image := text(expected[name])
		before := records(object(baseline["containers"])[name])
		submitted := records(object(target["containers"])[name])
		now := records(groups[name])
		raw := counts[name]
		if raw == nil {
			raw = object(baseline["counts"])[name]
			if n, ok := nativeInteger(raw); raw == nil || raw == false || raw == "" || ok && n == 0 {
				raw = len(before)
			}
		}
		count, valid := nativeInteger(raw)
		if !valid || count < 1 {
			rows = append(rows, nativeService(name, "unknown", "expected replica count missing"))
			continue
		}
		skipped := false
		for _, s := range records(verification["services"]) {
			v := object(s)
			if v["service"] == name && v["status"] == "skipped" {
				skipped = true
			}
		}
		old := map[string]bool{}
		for _, v := range before {
			old[text(object(v)["id"])] = true
		}
		if stack {
			if len(owner) == 0 {
				rows = append(rows, nativeService(name, "unknown", "submitted deployment markers unavailable"))
				continue
			}
			matches := true
			for _, v := range now {
				c := object(v)
				if old[text(c["id"])] {
					continue
				}
				for k, want := range owner {
					if text(object(c["markers"])[k]) != text(want) {
						matches = false
						break
					}
				}
			}
			if !matches {
				rows = append(rows, nativeService(name, "superseded", "replacement is not from the submitted deployment"))
				continue
			}
			if text(immutable[name]) == "" {
				rows = append(rows, nativeService(name, "unknown", "submitted immutable image unverified"))
				continue
			}
			original := map[string]bool{}
			for _, v := range submitted {
				original[text(object(v)["id"])] = true
			}
			if skipped && len(before) > 0 && maps.Equal(original, old) {
				waiting := int64(len(now)) != count
				for _, v := range now {
					id := text(object(v)["id"])
					waiting = waiting || id == "" || old[id]
				}
				if waiting {
					rows = append(rows, nativeService(name, "pending", "waiting for all replacement container identities"))
					continue
				}
				for _, v := range before {
					matches = matches && text(object(v)["image_id"]) == text(immutable[name])
				}
				for _, v := range now {
					c := object(v)
					matches = matches && text(c["image_id"]) == text(immutable[name]) && text(c["image"]) == image
				}
				if !matches {
					rows = append(rows, nativeService(name, "superseded", "replacement is not from the submitted deployment"))
					continue
				}
				enrolled[name] = now
				changed = true
				rows = append(rows, nativeService(name, "pending", "target identities enrolled; awaiting durable verification"))
				continue
			}
		}
		awaiting := len(submitted) == 0
		if !skipped {
			for _, v := range submitted {
				if old[text(object(v)["id"])] {
					awaiting = true
				}
			}
		}
		if awaiting {
			ready := len(before) > 0 && int64(len(now)) == count
			for _, v := range now {
				c := object(v)
				if text(c["id"]) == "" || old[text(c["id"])] || text(c["image_id"]) == "" || text(c["image"]) != image {
					ready = false
				}
			}
			if !ready {
				rows = append(rows, nativeService(name, "pending", "waiting for all new target container identities"))
				continue
			}
			matches := true
			for _, v := range now {
				if object(v)["image_id"] != immutable[name] {
					matches = false
				}
			}
			if !matches {
				rows = append(rows, nativeService(name, "pending", "waiting for submitted immutable image"))
				continue
			}
			enrolled[name] = now
			changed = true
			rows = append(rows, nativeService(name, "pending", "target identities enrolled; awaiting durable verification"))
			continue
		}
		matches := true
		for _, v := range now {
			if object(v)["image_id"] != immutable[name] {
				matches = false
			}
		}
		if !matches {
			rows = append(rows, nativeService(name, "superseded", "submitted immutable image changed"))
			continue
		}
		status, message := containerStatus(now, submitted, image, count)
		rows = append(rows, nativeService(name, status, message))
	}
	status := "healthy"
	if len(rows) == 0 {
		status = "unknown"
	}
	for _, candidate := range []string{"superseded", "unhealthy", "unsupported", "unknown", "pending"} {
		found := false
		for _, row := range rows {
			if object(row)["status"] == candidate {
				status = candidate
				found = true
				break
			}
		}
		if found {
			break
		}
	}
	result := nativeResult(status, "", rows)
	if changed {
		updated := maps.Clone(target)
		if updated == nil {
			updated = Object{}
		}
		updated["containers"] = enrolled
		result["verification_update"] = Object{"target": updated}
	}
	return result
}
