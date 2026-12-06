package deployplan

// KubeArtifactProof uses a captured Pod manifest (or an already pinned template), never a mutable registry tag. Membership is supplied by the bound source verifier.
func KubeArtifactProof(selected, channel Object, service, current, target, identity, membership string) (Object, error) {
	desired, ok := selected["target"].([]any)
	if !ok || len(desired) != 2 || service == "" {
		return nil, ErrEvidence
	}
	digest, _ := desired[1].(string)
	digest = canonicalImageID(digest)
	currentRepo, _, _ := splitArtifact(current)
	targetRepo, _, _ := splitArtifact(target)
	repo, _, actual := splitArtifact(identity)
	ids := []any{}
	same := false
	if actual != "" && repo == currentRepo && repo != "" {
		ids = append(ids, identity)
		same = digest != "" && currentRepo == targetRepo && (actual == digest || membership == "confirmed")
	}
	return Object{"source_id": selected["source_id"], "channel_name": selected["channel"], "service": service, "target": desired, "channel": channel, "aliases": []any{}, "image_ids": ids, "same_artifact": same}, nil
}
