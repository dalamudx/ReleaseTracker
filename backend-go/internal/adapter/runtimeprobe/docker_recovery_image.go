package runtimeprobe

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
)

// recoveryImage resolves only the captured local image, never its tag or a registry fallback.
func (e *Engine) recoveryImage(ctx context.Context, snap map[string]any) (string, error) {
	ev := obj(snap["recovery_evidence"])
	cfg := obj(snap["create_config"])
	id := strings.TrimPrefix(text(ev["image_id"]), "sha256:")
	if ev["schema"] != json.Number("1") || ev["config_observed"] != true || !nativeContainerID.MatchString(id) || cfg == nil || !reflect.DeepEqual(cfg["healthcheck"], ev["healthcheck"]) {
		return "", ErrResponse
	}
	if v := ev["healthcheck"]; v != nil {
		h := obj(v)
		if h == nil {
			return "", ErrResponse
		}
		if len(h) > 0 {
			test, _ := h["Test"].([]any)
			if len(test) == 0 {
				return "", ErrResponse
			}
			switch text(test[0]) {
			case "NONE", "CMD", "CMD-SHELL":
			default:
				return "", ErrResponse
			}
			for _, v := range test {
				if _, ok := v.(string); !ok {
					return "", ErrResponse
				}
			}
		}
	}
	if err := e.verifySnapshotDaemon(ctx, snap); err != nil {
		return "", err
	}
	id = "sha256:" + id
	var result struct {
		ID string `json:"Id"`
	}
	if err := e.getJSON(ctx, strings.TrimSuffix(e.target, "/version")+"/images/"+id+"/json", &result); err != nil {
		return "", err
	}
	if strings.TrimPrefix(result.ID, "sha256:") != strings.TrimPrefix(id, "sha256:") {
		return "", ErrResponse
	}
	if err := e.verifySnapshotDaemon(ctx, snap); err != nil {
		return "", err
	}
	return id, nil
}
