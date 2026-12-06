package sshruntime

import (
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/legacyjson"
)

var hiddenImageService = regexp.MustCompile(`(?i)^(env|environment|env_vars|command|args|entrypoint|labels|annotations|healthcheck|test|data|stringdata|values|secrets|configs|password|secret|token|api_key|apikey|access_token|refresh_token|client_secret|private_key|authorization|auth|cookie|set-cookie|bearer|.*_(password|token|secret|key|api_key|auth))$`)
var embeddedImageSecret = regexp.MustCompile(`(?i)([a-z]+://[^/\s]*:[^/\s]*@|-----BEGIN .*PRIVATE KEY|Bearer\s+)`)

// The reviewed plan changes only selected images; never expose the complete Compose render.
func sshImageDiff(current, targets map[string]string) map[string]any {
	lines := []any{}
	truncated := false
	for _, name := range slices.Sorted(maps.Keys(targets)) {
		if current[name] == targets[name] {
			continue
		}
		for i, image := range []string{current[name], targets[name]} {
			if len(lines) == 1000 {
				truncated = true
				break
			}
			masked := hiddenImageService.MatchString(name) || embeddedImageSecret.MatchString(image)
			value := "[REDACTED]"
			if !masked {
				value, _ = legacyjson.Compact(image)
			}
			chars := []rune(value)
			if len(chars) > 4096 {
				value = string(chars[:4096]) + "…"
				truncated = true
			}
			operation := "-"
			if i == 1 {
				operation = "+"
			}
			path := "/compose/services/" + strings.ReplaceAll(strings.ReplaceAll(name, "~", "~0"), "/", "~1") + "/image"
			lines = append(lines, map[string]any{"operation": operation, "path": path, "value": value, "redacted": masked})
		}
	}
	return map[string]any{"scope": "ssh_files", "lines": lines, "truncated": truncated}
}
