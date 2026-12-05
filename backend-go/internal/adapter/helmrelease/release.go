// Package helmrelease operates on one existing release through the Helm CLI; private values and raw command output are never diagnostics.
package helmrelease

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
	"gopkg.in/yaml.v3"
	"io"
	"k8s.io/apimachinery/pkg/util/validation"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ErrLegacyArtifact means old coordinates match but the installation cannot be proven. It is neither success nor permission to reapply.
var ErrLegacyArtifact = errors.New("helm_archive_installation_unverified")
var errIdentity = errors.New("helm_release_identity_unverified")
var errChanged = errors.New("helm_release_changed")
var errCommand = errors.New("helm_command_failed")
var errDigest = errors.New("helm_chart_digest_not_verified")
var errUnknown = errors.New("helm_submission_unconfirmed")
var sha = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

type Target struct{ Namespace, Name, Chart string }
type Release struct {
	target Target
	m      runtimeconn.Material
}

func (Release) String() string     { return "private bound Helm release" }
func (r Release) GoString() string { return r.String() }
func Open(m runtimeconn.Material, t Target) (*Release, error) {
	if len(validation.IsDNS1123Subdomain(t.Name)) != 0 || len(t.Name) > 53 || strings.TrimSpace(t.Chart) == "" {
		return nil, errIdentity
	}
	if _, e := runtimeprobe.HelmKubeconfig(m, t.Namespace); e != nil {
		return nil, e
	}
	return &Release{t, m}, nil
}

type capped struct {
	b    bytes.Buffer
	over bool
}

func (w *capped) Write(p []byte) (int, error) {
	if len(p) > 8<<20-w.b.Len() {
		w.over = true
		return 0, errCommand
	}
	return w.b.Write(p)
}
func (r *Release) command(ctx context.Context, args ...string) ([]byte, error) {
	k, e := runtimeprobe.HelmKubeconfig(r.m, r.target.Namespace)
	if e != nil {
		return nil, e
	}
	dir, e := os.MkdirTemp("", "rt-helm-")
	if e != nil {
		return nil, errCommand
	}
	defer os.RemoveAll(dir)
	conf := filepath.Join(dir, "access")
	if os.WriteFile(conf, k, 0600) != nil {
		return nil, errCommand
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "helm", append(args, "--namespace", r.target.Namespace, "--kubeconfig", conf)...)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + dir, "PATH=" + os.Getenv("PATH"), "HELM_PLUGINS=" + filepath.Join(dir, "plugins")}
	var w capped
	cmd.Stdout = &w
	cmd.Stderr = io.Discard
	if e = cmd.Run(); e != nil || w.over {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errCommand
	}
	return w.b.Bytes(), nil
}

type facts struct {
	RecordUID                          string
	Chart, Version, AppVersion, Status string
	Revision                           int
}
type Snapshot struct {
	Target   Target
	Facts    facts
	Values   map[string]any
	Manifest string
}

func (Snapshot) String() string     { return "private Helm snapshot" }
func (s Snapshot) GoString() string { return s.String() }
func (r *Release) facts(ctx context.Context) (facts, error) {
	var s struct {
		Name, Namespace string
		Version         int
		Info            struct{ Status string }
	}
	b, e := r.command(ctx, "status", r.target.Name, "-o", "json")
	if e != nil || json.Unmarshal(b, &s) != nil || s.Name != r.target.Name || s.Namespace != r.target.Namespace || s.Version < 1 || s.Info.Status == "" {
		return facts{}, errIdentity
	}
	b, e = r.command(ctx, "get", "metadata", r.target.Name, "-o", "json")
	var m struct {
		Name, Namespace, Chart, Version, AppVersion, Status string
		Revision                                            int
	}
	if e != nil { // Older Helm clients may lack get metadata. Only an unambiguous exact list entry can replace it.
		b, e = r.command(ctx, "list", "--all", "--filter", "^"+regexp.QuoteMeta(r.target.Name)+"$", "-o", "json")
		var rows []struct {
			Name, Namespace, Chart, Status string
			Revision                       json.Number
			AppVersion                     string `json:"app_version"`
		}
		if e != nil || json.Unmarshal(b, &rows) != nil || len(rows) != 1 {
			return facts{}, errIdentity
		}
		row := rows[0]
		n, err := row.Revision.Int64()
		if err != nil || int64(int(n)) != n || row.Name != s.Name || row.Namespace != s.Namespace || !strings.HasPrefix(row.Chart, r.target.Chart+"-") {
			return facts{}, errIdentity
		}
		m.Name, m.Namespace, m.Chart, m.Version, m.Revision, m.Status, m.AppVersion = row.Name, row.Namespace, r.target.Chart, strings.TrimPrefix(row.Chart, r.target.Chart+"-"), int(n), row.Status, row.AppVersion
	} else if json.Unmarshal(b, &m) != nil {
		return facts{}, errIdentity
	}
	if m.Revision != s.Version || m.Chart != r.target.Chart || m.Version == "" || m.Status != s.Info.Status || m.Name != "" && m.Name != s.Name || m.Namespace != "" && m.Namespace != s.Namespace {
		return facts{}, errIdentity
	}
	k, e := runtimeprobe.NewKubernetes(r.m)
	if e != nil {
		return facts{}, e
	}
	defer k.Close()
	uid, e := k.HelmRecordUID(ctx, r.target.Namespace, r.target.Name, m.Revision)
	if e != nil {
		return facts{}, errIdentity
	}
	return facts{RecordUID: uid, Chart: m.Chart, Version: m.Version, AppVersion: m.AppVersion, Status: m.Status, Revision: m.Revision}, nil
}
func (r *Release) Snapshot(ctx context.Context) (Snapshot, error) {
	f, e := r.facts(ctx)
	if e != nil {
		return Snapshot{}, e
	}
	rev := strconv.Itoa(f.Revision)
	b, e := r.command(ctx, "get", "values", r.target.Name, "--revision", rev, "-o", "json")
	if e != nil {
		return Snapshot{}, e
	}
	var values map[string]any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if d.Decode(&values) != nil || d.Decode(new(any)) != io.EOF {
		return Snapshot{}, errIdentity
	}
	if values == nil {
		values = map[string]any{}
	}
	m, e := r.command(ctx, "get", "manifest", r.target.Name, "--revision", rev)
	if e != nil || len(bytes.TrimSpace(m)) == 0 {
		return Snapshot{}, errIdentity
	}
	again, e := r.facts(ctx)
	if e != nil || f != again {
		return Snapshot{}, errChanged
	}
	return Snapshot{r.target, f, values, string(m)}, nil
}

// Artifact is evidence previously recorded for one installed revision, not a digest inferred from chart name or values.
type Artifact = deployplan.HelmArtifact
type Checkpoint func(context.Context, Snapshot) error

func (s Snapshot) At(version, digest string, installed Artifact) bool {
	return s.Facts.Status == "deployed" && s.Facts.Version == version && (digest == "" || sha.MatchString(digest) && installed.RecordUID != "" && installed.RecordUID == s.Facts.RecordUID && installed.Revision == s.Facts.Revision && installed.Version == version && installed.Digest == digest)
}

// Upgrade uses only the checked local archive. The caller must implement durable review/lease/marker admission in checkpoint. Never install a missing release or retry the CLI write.
func (r *Release) Upgrade(ctx context.Context, before Snapshot, target Artifact, archive []byte, installed Artifact, checkpoint Checkpoint) (Snapshot, bool, error) {
	return r.upgrade(ctx, before, target, archive, installed, checkpoint, false)
}

// ReapplyConfirmed is exclusively for a current legacy takeover review. The required checkpoint must validate and consume explicit administrator confirmation in the write-marker transaction.
func (r *Release) ReapplyConfirmed(ctx context.Context, before Snapshot, target Artifact, archive []byte, installed Artifact, checkpoint Checkpoint) (Snapshot, bool, error) {
	return r.upgrade(ctx, before, target, archive, installed, checkpoint, true)
}
func (r *Release) upgrade(ctx context.Context, before Snapshot, target Artifact, archive []byte, installed Artifact, checkpoint Checkpoint, reapply bool) (Snapshot, bool, error) {
	if before.Target != r.target || before.Facts.Status != "deployed" || target.Version == "" || !sha.MatchString(target.Digest) || checkpoint == nil {
		return Snapshot{}, false, errIdentity
	}
	live, e := r.Snapshot(ctx)
	if e != nil || !reflect.DeepEqual(live, before) {
		return Snapshot{}, false, errChanged
	}
	legacy := live.legacyMatch(target, installed)
	if reapply && !legacy {
		return Snapshot{}, false, errChanged
	}
	if legacy && !reapply {
		return Snapshot{}, false, ErrLegacyArtifact
	}
	if live.At(target.Version, target.Digest, installed) {
		return live, false, nil
	}
	sum := sha256.Sum256(archive)
	if len(archive) == 0 || len(archive) > 64<<20 || "sha256:"+hex.EncodeToString(sum[:]) != target.Digest {
		return Snapshot{}, false, errDigest
	}
	dir, e := os.MkdirTemp("", "rt-chart-")
	if e != nil {
		return Snapshot{}, false, errCommand
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "target.tgz")
	if os.WriteFile(path, archive, 0600) != nil {
		return Snapshot{}, false, errCommand
	}
	info, e := r.command(ctx, "show", "chart", path)
	if e != nil || !chartMetadata(info, r.target.Chart, target.Version) {
		return Snapshot{}, false, errDigest
	}
	live, e = r.Snapshot(ctx)
	if e != nil || !reflect.DeepEqual(live, before) {
		return Snapshot{}, false, errChanged
	}
	if e = checkpoint(ctx, live); e != nil {
		return Snapshot{}, false, e
	}
	b, e := r.command(ctx, "upgrade", r.target.Name, path, "--reuse-values", "-o", "json")
	var receipt struct {
		Name, Namespace string
		Version         int
	}
	if e != nil || json.Unmarshal(b, &receipt) != nil || receipt.Name != r.target.Name || receipt.Namespace != r.target.Namespace || receipt.Version != before.Facts.Revision+1 {
		return Snapshot{}, true, errUnknown
	}
	after, e := r.Snapshot(ctx)
	if e != nil || after.Facts.Revision != receipt.Version || after.Facts.Version != target.Version || after.Facts.Status != "deployed" || !reflect.DeepEqual(after.Values, before.Values) {
		return Snapshot{}, true, errUnknown
	}
	return after, true, nil
}
func chartMetadata(b []byte, name, version string) bool {
	var meta struct{ Name, Version string }
	return yaml.Unmarshal(b, &meta) == nil && meta.Name == name && meta.Version == version
}
