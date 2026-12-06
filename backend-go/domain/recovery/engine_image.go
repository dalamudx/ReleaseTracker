package recovery

import (
	"encoding/json"
	"reflect"
	"regexp"
	"strings"
)

var engineImageID = regexp.MustCompile(`^[0-9a-f]{64}$`)

// CapturedDockerImage requires immutable image and health-check evidence, not just a display tag.
func CapturedDockerImage(snapshot Object) (string, error) {
	ev, _ := snapshot["recovery_evidence"].(Object)
	cfg, _ := snapshot["create_config"].(Object)
	raw, _ := ev["image_id"].(string)
	id := strings.TrimPrefix(raw, "sha256:")
	if ev["schema"] != json.Number("1") || ev["config_observed"] != true || !engineImageID.MatchString(id) || cfg == nil || !reflect.DeepEqual(cfg["healthcheck"], ev["healthcheck"]) {
		return "", ErrReview
	}
	if v := ev["healthcheck"]; v != nil {
		h, ok := v.(Object)
		if !ok {
			return "", ErrReview
		}
		if len(h) > 0 {
			test, _ := h["Test"].([]any)
			if len(test) == 0 {
				return "", ErrReview
			}
			switch test[0] {
			case "NONE", "CMD", "CMD-SHELL":
			default:
				return "", ErrReview
			}
			for _, item := range test {
				if _, ok := item.(string); !ok {
					return "", ErrReview
				}
			}
		}
	}
	return "sha256:" + id, nil
}
