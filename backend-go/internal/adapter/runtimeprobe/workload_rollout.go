package runtimeprobe

// Controller counters indicate convergence, not image identity. The caller must still verify every owned Pod.
func (d workloadDocument) rollout(gen int64) (int, string, string) {
	return d.rolloutLimit(gen, 100)
}

func (d workloadDocument) rolloutLimit(gen int64, limit int) (int, string, string) {
	n := 1
	if d.Spec.Replicas != nil {
		n = *d.Spec.Replicas
	}
	s := d.Status
	if d.Kind == "DaemonSet" {
		n = s.DesiredNumberScheduled
	}
	if s.ObservedGeneration < gen {
		return n, "pending", "Waiting for controller rollout"
	}
	if d.Kind != "Deployment" {
		strategy := d.Spec.UpdateStrategy
		if strategy.Type != "" && strategy.Type != "RollingUpdate" || strategy.RollingUpdate.Partition != 0 {
			return n, "unsupported", "OnDelete or partitioned rollouts require manual verification"
		}
	}
	if n > limit {
		return n, "unknown", "Replica evidence unavailable"
	}
	if n <= 0 {
		return n, "pending", "Waiting for controller rollout"
	}
	counts := s.Replicas == n && s.UpdatedReplicas == n && s.ReadyReplicas == n
	done := false
	switch d.Kind {
	case "Deployment":
		for _, c := range s.Conditions {
			if c.Type == "Progressing" && (c.Status == "True" && c.Reason == "NewReplicaSetAvailable" || c.Status == "False" && c.Reason == "ProgressDeadlineExceeded") {
				done = counts && s.AvailableReplicas == n && s.UnavailableReplicas == 0
				break
			}
		}
	case "StatefulSet":
		done = counts && s.UpdateRevision != "" && s.CurrentRevision == s.UpdateRevision
	case "DaemonSet":
		done = s.UpdatedNumberScheduled == n && s.NumberReady == n && s.NumberAvailable == n && s.NumberUnavailable == 0 && s.NumberMisscheduled == 0
	default:
		return n, "unsupported", "Unsupported workload controller"
	}
	if !done {
		return n, "pending", "Waiting for controller rollout"
	}
	return n, "healthy", "Submitted rollout complete"
}
