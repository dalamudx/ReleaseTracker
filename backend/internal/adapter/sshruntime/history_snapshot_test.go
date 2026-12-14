package sshruntime

import (
	"fmt"
	"strings"
	"testing"
)

func TestSSHHistoryMovedTag(t *testing.T) {
	old, moved := strings.Repeat("a", 64), strings.Repeat("b", 64)
	digest := "@sha256:" + strings.Repeat("c", 64)
	alias := "docker.io/library/nginx" + digest
	for _, mode := range []string{"original", "missing", "foreign", "mismatch"} {
		t.Run(mode, func(t *testing.T) {
			read := func(args []string) (string, error) {
				switch args[len(args)-1] {
				case "nginx:latest":
					return "sha256:" + moved, nil
				case "sha256:" + old:
					if mode == "missing" {
						return "", errIdentity
					}
					ref := alias
					if mode == "foreign" {
						ref = "other.test/nginx" + digest
					}
					return fmt.Sprintf(`[{"Id":"sha256:%s","RepoDigests":[%q]}]`, old, ref), nil
				case alias:
					if mode == "mismatch" {
						return moved, nil
					}
					return old, nil
				default:
					t.Fatalf("unexpected image lookup %v", args)
					return "", errIdentity
				}
			}
			got, err := historyAlias("docker", "nginx:latest", old, read)
			if mode == "original" && (got != alias || err != nil) || mode != "original" && (got != "" || err == nil) {
				t.Fatal(got, err)
			}
		})
	}
}
