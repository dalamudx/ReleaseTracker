package sshruntime

import (
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"strings"
)

// Read only the selected project's containers and the immutable IDs they report, never resolve a target tag through image inspect.
func runningSSHArtifacts(engine, project, service string, read func([]string) (string, error)) ([]string, map[string]deployplan.SSHImageRecord, error) {
	ids, e := serviceContainerIDs(engine, project, service, read)
	if e != nil {
		return nil, nil, e
	}
	var running []string
	records := map[string]deployplan.SSHImageRecord{}
	for id := range ids {
		c, e := inspectServiceContainer(engine, project, service, id, read)
		if e != nil {
			return nil, nil, e
		}
		if !c.State.Running {
			continue
		}
		raw := strings.TrimPrefix(c.Image, "sha256:")
		if !nativeID.MatchString(raw) {
			running = append(running, "")
			continue
		}
		key := "sha256:" + raw
		running = append(running, key)
		if _, ok := records[key]; ok {
			continue
		}
		info, e := read([]string{engine, "image", "inspect", key})
		if e != nil {
			continue
		}
		var imgs []deployplan.SSHImageRecord
		if json.Unmarshal([]byte(info), &imgs) == nil && len(imgs) == 1 {
			records[key] = imgs[0]
		}
	}
	return running, records, nil
}
