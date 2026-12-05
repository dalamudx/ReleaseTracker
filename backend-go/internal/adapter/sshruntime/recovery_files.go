package sshruntime

import (
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"path"
	"regexp"
	"slices"
	"unicode/utf8"
)

var errRecoveryFiles = errors.New("ssh_recovery_files_unverified")
var lockToken = regexp.MustCompile(`^[0-9a-f]{32}$`)
var fileDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

type savedFileChange struct {
	Path   string
	Before *string
	After  string `json:"after_sha256"`
}
type recoveryFiles struct {
	Inputs   map[string]*string
	Changes  []savedFileChange
	Token    string `json:"lock_token"`
	LockPath string `json:"lock_path"`
}
type fileDecision struct {
	change       *savedFileChange
	checkRuntime bool
}

func (fileDecision) String() string     { return "private SSH file review" }
func (r fileDecision) GoString() string { return r.String() }

func projectLockPath(directory, project string) string {
	return (runtimeconn.SSHProjectOwner{Directory: directory, Project: project}).LockPath()
}

// Evaluate before staging any bytes. Neither a matching file nor a matching lock proves the original containers were restored.
func (p ComposeProject) reviewRecoveryFiles(directory, action string, saved recoveryFiles, live SourceInputs, owner *string, lockPresent bool) (fileDecision, error) {
	var zero fileDecision
	if _, e := p.ProjectArgs(false); e != nil || !path.IsAbs(directory) || path.Clean(directory) != directory || action != "restore_files" && action != "verify_and_unlock" || !lockToken.MatchString(saved.Token) || len(saved.Changes) > 1 {
		return zero, errRecoveryFiles
	}
	expectedLock := projectLockPath(directory, p.Project)
	if saved.LockPath != expectedLock || lockPresent && (owner == nil || *owner != saved.Token) || !lockPresent && (owner != nil || action != "verify_and_unlock") {
		return zero, errRecoveryFiles
	}
	names := slices.Clone(p.Config)
	if len(p.Env) == 0 {
		names = append(names, ".env")
	} else {
		names = append(names, p.Env...)
	}
	if p.Strategy == "override" {
		names = append(names, ".releasetracker-"+p.Project+".override.yml")
	}
	if len(names) != len(saved.Inputs) || len(live.files) != len(saved.Inputs) {
		return zero, errRecoveryFiles
	}
	authorized := map[string]bool{}
	for _, n := range names {
		if !path.IsAbs(n) {
			n = path.Join(p.Dir, n)
		}
		if authorized[n] {
			return zero, errRecoveryFiles
		}
		authorized[n] = true
	}
	var changed string
	if len(saved.Changes) == 1 {
		changed = saved.Changes[0].Path
		if !authorized[changed] || (p.Strategy == "override" && changed != path.Join(p.Dir, ".releasetracker-"+p.Project+".override.yml")) || (saved.Changes[0].Before == nil && p.Strategy != "override") {
			return zero, errRecoveryFiles
		}
	}
	result := fileDecision{checkRuntime: action == "verify_and_unlock"}
	for n, h := range saved.Inputs {
		current, ok := live.files[n]
		if !authorized[n] || !ok || h != nil && !fileDigest.MatchString(*h) || current != nil && (len(*current) > 1<<20 || !utf8.ValidString(*current)) {
			return zero, errRecoveryFiles
		}
		same := current == nil && h == nil || current != nil && h != nil && fileHash(*current) == *h
		if n != changed {
			if !same {
				return zero, errRecoveryFiles
			}
			continue
		}
		c := &saved.Changes[0]
		before := c.Before
		if !fileDigest.MatchString(c.After) || (before == nil) != (h == nil) || before != nil && (len(*before) > 1<<20 || !utf8.ValidString(*before) || fileHash(*before) != *h) {
			return zero, errRecoveryFiles
		}
		if same {
			continue
		}
		if current == nil || fileHash(*current) != c.After {
			return zero, errRecoveryFiles
		}
		if action == "restore_files" {
			result.change = c
		}
	}
	return result, nil
}
