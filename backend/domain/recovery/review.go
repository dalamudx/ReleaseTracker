// Package recovery binds an explicit confirmation to a scoped historical snapshot and a fresh runtime observation.
package recovery

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend/domain/executormgmt"
	"github.com/dalamudx/ReleaseTracker/backend/domain/legacyjson"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

type Object = map[string]any

var ErrReview = errors.New("Refresh the configuration diff and confirm again.")
var ErrHelmRevision = errors.New("The saved Helm revision is missing, changed, or not older than the current revision.")

type Comparison struct {
	identity         Object
	current, desired Object
}

func NewComparison(uid string, current, desired Object) Comparison {
	if uid == "" {
		return Comparison{}
	}
	identity := LiveIdentity(Object{"mode": "kubernetes_workload", "deployment_environment_type": "kubernetes"}, uid)
	return Comparison{identity, current, desired}
}

// NewHelmComparison binds a reviewed Helm release revision rollback to its live release record UID.
func NewHelmComparison(ref Object, revisionUID string, current, desired Object) Comparison {
	if revisionUID == "" || ref == nil {
		return Comparison{}
	}
	identity := LiveIdentity(Object{
		"mode":                        "helm_release",
		"deployment_environment_type": "kubernetes",
		"namespace":                   ref["namespace"],
		"release_name":                ref["release_name"],
		"chart_name":                  ref["chart_name"],
	}, revisionUID)
	// Keep private Helm documents opaque: even keys can contain sensitive data.
	project := func(in Object) Object {
		out := maps.Clone(in)
		for _, field := range []string{"values", "manifest"} {
			raw, err := json.Marshal(in[field])
			if err != nil {
				return nil
			}
			out[field] = fmt.Sprintf("%x", sha256.Sum256(raw))
		}
		return out
	}
	return Comparison{identity, project(current), project(desired)}
}
func (Comparison) String() string     { return "private recovery comparison" }
func (c Comparison) GoString() string { return c.String() }

// NormalizeConfiguration follows the release diff representation without retaining input map references.
func NormalizeConfiguration(v Object) Object { return normalize(v, "").(Object) }
func normalize(v any, key string) any {
	switch v := v.(type) {
	case Object:
		m := Object{}
		for k, val := range v {
			m[k] = normalize(val, k)
		}
		return m
	case []any:
		m := Object{}
		env := strings.EqualFold(key, "env") || strings.EqualFold(key, "environment")
		for _, val := range v {
			s, ok := val.(string)
			name, value, cut := strings.Cut(s, "=")
			if !env || !ok || !cut {
				env = false
				break
			}
			if _, dup := m[name]; dup {
				env = false
				break
			}
			m[name] = value
		}
		if env {
			return m
		}
		m = Object{}
		named := len(v) > 0
		for _, val := range v {
			row, _ := val.(Object)
			name, ok := row["name"].(string)
			if _, dup := m[name]; !ok || dup {
				named = false
				break
			}
			rest := maps.Clone(row)
			delete(rest, "name")
			m[name] = normalize(rest, "")
		}
		if named {
			return m
		}
		list := make([]any, len(v))
		for i, val := range v {
			list[i] = normalize(val, "")
		}
		return list
	default:
		return v
	}
}
func ProjectSpec(spec Object) Object {
	spec = maps.Clone(spec)
	if tpl, ok := spec["template"].(Object); ok {
		tpl = maps.Clone(tpl)
		if meta, ok := tpl["metadata"].(Object); ok {
			meta = maps.Clone(meta)
			for _, k := range strings.Fields("uid resourceVersion generation creationTimestamp deletionTimestamp deletionGracePeriodSeconds managedFields selfLink") {
				delete(meta, k)
			}
			tpl["metadata"] = meta
		}
		spec["template"] = tpl
	}
	return Object{"spec": normalize(spec, "")}
}

type Line struct {
	Operation string `json:"operation"`
	Path      string `json:"path"`
	Value     string `json:"value"`
	Redacted  bool   `json:"redacted"`
}
type Diff struct {
	Scope          string  `json:"scope"`
	Lines          []Line  `json:"lines"`
	Truncated      bool    `json:"truncated"`
	CurrentMissing bool    `json:"current_missing"`
	PinsObserved   bool    `json:"pins_observed_addresses,omitempty"`
	Fingerprint    *string `json:"review_fingerprint"`
}

// Values outside the small public allowlist are masked; the MAC still covers original private values.
// ConfigurationDiff is the shared redacted comparison for deployment and recovery previews.
func ConfigurationDiff(current, desired Object) Diff {
	return configurationDiff(current, desired, false)
}

// ContainerConfigurationDiff uses the same public image allowlist as single-container recovery.
func ContainerConfigurationDiff(current, desired Object) Diff {
	return configurationDiff(current, desired, true)
}

// Native group diffs may show image references, but never through a redacted container name.
func publicContainerImagePath(path string) bool {
	if path == "/image" || path == "/create_config/image" {
		return true
	}
	return publicMemberField(path, "/create_config/image")
}

func publicMemberField(path, suffix string) bool {
	member, ok := strings.CutPrefix(path, "/containers/")
	if !ok {
		return false
	}
	member, ok = strings.CutSuffix(member, suffix)
	if !ok || member == "" || strings.Contains(member, "/") || executormgmt.SensitiveSnapshotKey(member) {
		return false
	}
	switch strings.ToLower(member) {
	case "env", "environment", "env_vars", "command", "args", "entrypoint", "labels", "annotations", "healthcheck", "test", "data", "stringdata", "values", "secrets", "configs":
		return false
	}
	return true
}
func configurationDiff(current, desired Object, native bool) Diff {
	d := Diff{Scope: "workload_spec", Lines: []Line{}}
	if _, ok := desired["images"]; ok {
		d.Scope = "container_images"
	}
	if native {
		d.Scope = "container_configuration"
		d.PinsObserved = pinsObservedAddresses(desired)
	}
	var visit func(a any, hasA bool, b any, hasB bool, path string)
	visit = func(a any, hasA bool, b any, hasB bool, path string) {
		if d.Truncated || hasA == hasB && reflect.DeepEqual(a, b) {
			return
		}
		am, ao := a.(Object)
		bm, bo := b.(Object)
		if (ao || !hasA) && (bo || !hasB) && len(am)+len(bm) > 0 {
			keys := maps.Clone(am)
			if keys == nil {
				keys = Object{}
			}
			maps.Copy(keys, bm)
			for _, k := range slices.Sorted(maps.Keys(keys)) {
				av, ha := am[k]
				bv, hb := bm[k]
				visit(av, ha, bv, hb, path+"/"+strings.ReplaceAll(strings.ReplaceAll(k, "~", "~0"), "/", "~1"))
			}
			return
		}
		al, la := a.([]any)
		bl, lb := b.([]any)
		if la && lb {
			ok := listChanges(al, bl, func(index int, a any, ha bool, b any, hb bool) { visit(a, ha, b, hb, path+"/"+strconv.Itoa(index)) })
			if !ok {
				d.Truncated = true
			}
			return
		}
		emit := func(op string, v any) {
			if len(d.Lines) >= 1000 {
				d.Truncated = true
				return
			}
			b, e := json.Marshal(v)
			if e != nil || len(b) > 4096 || len(path) > 4096 {
				d.Truncated = true
				return
			}
			safe := false
			if path == "/spec/replicas" {
				_, safe = v.(json.Number)
			}
			if strings.HasPrefix(path, "/compose/services/") && strings.HasSuffix(path, "/image") && strings.Count(path, "/") == 4 || native && publicContainerImagePath(path) || strings.HasPrefix(path, "/images/") || strings.HasPrefix(path, "/spec/template/spec/containers/") && strings.HasSuffix(path, "/image") && strings.Count(path, "/") == 6 || strings.HasPrefix(path, "/spec/template/spec/initContainers/") && strings.HasSuffix(path, "/image") && strings.Count(path, "/") == 6 {
				s, ok := v.(string)
				safe = ok && !strings.ContainsAny(s, " \r\n\t") && !strings.Contains(s, "://") && (!strings.Contains(s, "@") || strings.Contains(s, "@sha256:"))
			}
			if (strings.HasPrefix(path, "/spec/template/spec/containers/") || strings.HasPrefix(path, "/spec/template/spec/initContainers/")) && strings.HasSuffix(path, "/imagePullPolicy") && strings.Count(path, "/") == 6 {
				s, ok := v.(string)
				safe = ok && slices.Contains([]string{"Always", "IfNotPresent", "Never"}, s)
			}
			value := "[REDACTED]"
			if native {
				value = "***REDACTED***"
				if v == nil && (path == "/networks/network_mode" || publicMemberField(path, "/networks/network_mode")) || string(b) == "{}" && (path == "/networks/endpoints" || publicMemberField(path, "/networks/endpoints")) {
					safe = true
				}
			}
			if safe {
				value = string(b)
			}
			d.Lines = append(d.Lines, Line{op, path, value, !safe})
		}
		if hasA {
			emit("-", a)
		}
		if hasB {
			emit("+", b)
		}
	}
	visit(current, true, desired, true, "")
	return d
}

func (c Comparison) Review(key []byte, executor, conn, snap Object, id int64) (Diff, error) {
	if len(key) == 0 || id <= 0 || c.identity == nil || c.current == nil || c.desired == nil {
		return Diff{Scope: "workload_spec", Lines: []Line{}}, ErrReview
	}
	d := configurationDiff(c.current, c.desired, c.identity["deployment_environment_type"] != "kubernetes")
	if executor["deployment_environment_type"] == "portainer" || c.identity["deployment_environment_type"] == "portainer" {
		if executor["deployment_environment_type"] != "portainer" || !c.coversBoundStack(executor) {
			return Diff{}, ErrReview
		}
		d.Scope = "stack_configuration"
	} else if c.identity["deployment_environment_type"] == "ssh" {
		d.Scope = "ssh_services"
	} else if c.identity["mode"] == "docker_compose" {
		d.Scope = "compose_configuration"
	} else if c.identity["mode"] == "helm_release" {
		d.Scope = "helm_configuration"
	} else if c.identity["mode"] == "kubernetes_workload" && c.desired["images"] != nil {
		d.Scope = "container_images"
	}
	if d.Truncated {
		return d, nil
	}
	binding := Object{
		"executor": legacyjson.ExecutorV1(executor), "connection": conn, "snapshot_id": id,
		"snapshot": legacyjson.EnvironmentV1(snap, "snapshots"), "live_identity": legacyjson.EnvironmentV1(c.identity, "members"),
		"current": c.current, "desired": c.desired,
	}
	raw, e := legacyjson.SnapshotBytes(binding)
	if e != nil {
		return Diff{}, ErrReview
	}
	mac := hmac.New(sha256.New, key)
	fmt.Fprint(mac, "recovery-review-v1:")
	mac.Write(raw)
	s := hex.EncodeToString(mac.Sum(nil))
	d.Fingerprint = &s
	return d, nil
}
