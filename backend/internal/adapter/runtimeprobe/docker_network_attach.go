package runtimeprobe

import (
	"encoding/json"
	"maps"
	"slices"
)

// Older Docker APIs accept only the primary endpoint on create. Keep the others for explicit attachment.
func splitDockerEndpoints(body map[string]any) map[string]any {
	endpoints := obj(obj(body["NetworkingConfig"])["EndpointsConfig"])
	if len(endpoints) < 2 {
		return nil
	}
	primary := text(obj(body["HostConfig"])["NetworkMode"])
	body["NetworkingConfig"] = map[string]any{"EndpointsConfig": map[string]any{primary: endpoints[primary]}}
	other := maps.Clone(endpoints)
	delete(other, primary)
	return other
}
func connectDockerEndpoints(id string, extra map[string]any, write func(string, string, []byte, int) ([]byte, error)) error {
	for _, name := range slices.Sorted(maps.Keys(extra)) {
		ep := obj(extra[name])
		data, err := json.Marshal(map[string]any{"Container": id, "EndpointConfig": ep})
		if err != nil {
			return err
		}
		if _, err = write("POST", "/networks/"+text(ep["NetworkID"])+"/connect", data, 200); err != nil {
			return err
		}
	}
	return nil
}
func dockerEndpointAliases(ep map[string]any, id string) []string {
	var names []string
	for _, v := range asReplicaList(ep["Aliases"]) {
		s := text(v)
		if s != id && s != id[:min(len(id), 12)] {
			names = append(names, s)
		}
	}
	slices.Sort(names)
	return names
}
