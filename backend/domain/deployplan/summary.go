package deployplan

// OwnershipReason checks runtime markers only. A matching marker never establishes database ownership.
func (ev Evidence) OwnershipReason(installation, target string) string {
	missing := len(ev.Markers) == 0
	for _, m := range ev.Markers {
		owner, ownerOK := m[prefix+"managed-by"].(string)
		tid, targetOK := m[prefix+"target-id"].(string)
		schema, schemaOK := m[prefix+"schema"].(string)
		if (!ownerOK && m[prefix+"managed-by"] != nil) || (owner != "" && owner != installation) {
			return "foreign_owner"
		}
		if (!targetOK && m[prefix+"target-id"] != nil) || (tid != "" && tid != target) {
			return "target_marker_conflict"
		}
		if (!schemaOK && m[prefix+"schema"] != nil) || (schema != "" && schema != "1") {
			return "marker_schema_unsupported"
		}
		missing = missing || owner == "" || tid == "" || schema == ""
	}
	if missing {
		return "marker_missing"
	}
	return ""
}

// SameTagUpdate reports a different artifact for an existing tag, not just equal version strings.
func (ev Evidence) SameTagUpdate() bool {
	for _, proof := range ev.VersionEvidence {
		if ev.sameTagUpdate(proof) != nil {
			return true
		}
	}
	return false
}

func (ev Evidence) sameTagUpdate(proof Object) Object {
	target, _ := proof["target"].([]any)
	ids, _ := proof["image_ids"].([]any)
	if proof["same_artifact"] != false || len(ids) == 0 || len(target) != 2 {
		return nil
	}
	current, _ := ev.Configuration["current_image"].(string)
	service, grouped := proof["service"].(string)
	if grouped {
		services, _ := ev.Configuration["current_services"].(Object)
		current, _ = services[service].(string)
	}
	tag := imageTag(current)
	digest, _ := target[1].(string)
	digest = canonicalImageID(digest)
	if tag == "" || tag != target[0] || digest == "" {
		return nil
	}
	update := Object{"tag": tag, "target_digest": digest}
	if grouped {
		update["service"] = service
	}
	// Engine image IDs are configuration hashes, not registry manifest digests.
	if ev.Configuration["mode"] == "kubernetes_workload" && len(ids) == 1 {
		identity, _ := ids[0].(string)
		if _, _, running := splitArtifact(identity); running != "" {
			update["current_digest"] = running
		}
	}
	return update
}

// PublicSummary allowlists review metadata; raw runtime configuration and version proofs stay private.
// ConfigurationDiff must already be the adapter's sanitized public diff, not arbitrary runtime data.
func PublicSummary(label string, p Object, ev Evidence) (Object, error) {
	identity, e := digest([]any{ev.Runtime, ev.Target})
	if e != nil {
		return nil, e
	}
	configuration, e := digest(ev.Configuration)
	if e != nil {
		return nil, e
	}
	var policy, desired any
	if reason := VersionPolicyReason(p, ev); reason != "" {
		policy = reason
	}
	if ev.DesiredHash != nil {
		desired = *ev.DesiredHash
	}
	targets, _ := p["targets"].([]any)
	unchanged := []any{}
	var updates []Object
	for _, proof := range ev.VersionEvidence {
		if proof["same_artifact"] == true {
			unchanged = append(unchanged, proof["service"])
		} else if update := ev.sameTagUpdate(proof); update != nil {
			updates = append(updates, update)
		}
	}
	out := Object{"version_policy_reason": policy, "schema": 1, "target_label": label, "identity_key": identity, "configuration_fingerprint": configuration, "recovery_scope": ev.Recovery, "includes_application_data": false, "automatic_rollback": false, "source_count": len(targets), "desired_configuration_hash": desired, "unchanged_services": unchanged}
	if len(updates) > 0 {
		out["same_tag_updates"] = updates
	}
	if ev.ConfigurationDiff != nil {
		out["configuration_diff"] = ev.ConfigurationDiff
	}
	return out, nil
}
