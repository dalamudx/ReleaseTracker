package helmrelease

import (
	"context"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
	"k8s.io/apimachinery/pkg/util/validation"
	"regexp"
)

// DiscoveryMetadata is optional display data, never an installation receipt or authorization to write.
func DiscoveryMetadata(ctx context.Context, m runtimeconn.Material, ns, name string) map[string]string {
	if len(name) > 53 || len(validation.IsDNS1123Subdomain(name)) != 0 {
		return nil
	}
	r := Release{target: Target{Namespace: ns, Name: name}, m: m}
	var s struct {
		Version int
		Info    struct{ Status string }
	}
	if b, e := r.command(ctx, "status", name, "-o", "json"); e == nil {
		_ = json.Unmarshal(b, &s)
	}
	type displayRecord struct {
		Name, Namespace, Chart, Version, AppVersion, Status string
		Revision                                            json.Number
	}
	var rec displayRecord
	b, e := r.command(ctx, "get", "metadata", name, "-o", "json")
	if e != nil || json.Unmarshal(b, &rec) != nil || rec == (displayRecord{}) {
		b, e = r.command(ctx, "list", "--all", "--filter", "^"+regexp.QuoteMeta(name)+"$", "-o", "json")
		var rows []struct {
			Name, Namespace, Chart, Status string
			Revision                       json.Number
			App                            string `json:"app_version"`
		}
		if e != nil || json.Unmarshal(b, &rows) != nil || len(rows) != 1 {
			return nil
		}
		v := rows[0]
		rec.Name, rec.Namespace, rec.Status, rec.Revision, rec.AppVersion = v.Name, v.Namespace, v.Status, v.Revision, v.App
		rec.Chart, rec.Version = runtimeprobe.SplitDisplayChart(v.Chart)
		if rec.Version == "" {
			rec.Chart = ""
		}
	}
	rev, e := rec.Revision.Int64()
	if e != nil || rev <= 0 || s.Version != 0 && rev != int64(s.Version) || s.Info.Status != "" && rec.Status != "" && s.Info.Status != rec.Status || rec.Name != "" && rec.Name != name || rec.Namespace != "" && rec.Namespace != ns {
		return nil
	}
	return map[string]string{"chart_name": rec.Chart, "chart_version": rec.Version, "app_version": rec.AppVersion}
}
