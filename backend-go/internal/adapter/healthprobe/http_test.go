package healthprobe

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/outboundhttp"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/readiness"
)

func TestReleasedManualHTTP(t *testing.T) {
	path := os.Getenv("RT_APPLICATION_HTTP")
	if path == "" {
		t.Skip("requires released HTTP oracle in isolated network namespace")
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	var rows []struct{ Profile, Native, Want readiness.Object }
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	if e = d.Decode(&rows); e != nil || len(rows) != 13 {
		t.Fatal(e, len(rows))
	}
	l, e := net.Listen("tcp4", "11.0.0.1:8080")
	if e != nil {
		t.Fatal(e)
	}
	srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Probe") != "isolated" {
			t.Error("missing configured header")
		}
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/unexpected", 302)
		case "/failed":
			w.WriteHeader(503)
		case "/ok":
			w.Write([]byte("ready:42"))
		case "/long":
			w.Write([]byte(strings.Repeat("界", 8192) + "ready"))
		case "/invalid":
			w.Write([]byte{0xff, 0xff})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})}
	go srv.Serve(l)
	defer srv.Close()
	for _, r := range rows {
		probe := WithApplication(func(context.Context, readiness.Object, readiness.Object) (readiness.Object, error) {
			return r.Native, nil
		}, outboundhttp.Client{}.Probe, nil)
		got, e := probe(t.Context(), readiness.Object{"health_check": r.Profile}, nil)
		if e != nil || !reflect.DeepEqual(got, r.Want) {
			t.Errorf("%v: got %v, %v; want %v", r.Profile["http"].(readiness.Object)["path"], got, e, r.Want)
		}
	}
}
