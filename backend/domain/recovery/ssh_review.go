package recovery

// NewSSHComparison binds the private file plan and live replicas without exposing Compose inputs.
func NewSSHComparison(evidence Object, current, desired map[string]string) Comparison {
	project := func(images map[string]string) Object {
		services := Object{}
		for name, image := range images {
			services[name] = Object{"image": image}
		}
		return Object{"compose": Object{"services": services}}
	}
	return Comparison{Object{"deployment_environment_type": "ssh", "mode": "ssh_compose", "evidence": evidence}, project(current), project(desired)}
}
