package deployplan

// DockerComposeWrites omits a bound service only when both its configured reference and its running artifact already match.
func DockerComposeWrites(bindings BoundServices, ev Evidence) (BoundServices, error) {
	if ev.Recovery != "compose_config" || len(bindings) == 0 {
		return nil, ErrEvidence
	}
	current, _ := ev.Configuration["current_services"].(Object)
	unchanged := map[string]bool{}
	for _, p := range ev.VersionEvidence {
		if s, ok := p["service"].(string); ok && p["same_artifact"] == true {
			unchanged[s] = true
		}
	}
	writes := BoundServices{}
	for service, b := range bindings {
		image, _ := current[service].(string)
		target, err := ServiceImage(image, b.SourceImage, b.Registry, b.Tag, b.Digest, b.Selection, b.Reference)
		if err != nil {
			return nil, err
		}
		if image != target || !unchanged[service] {
			writes[service] = b
		}
	}
	return writes, nil
}
