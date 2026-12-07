package healthprobe

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/readiness"
	"net"
	"os"
	"reflect"
	"strconv"
	"testing"
	"time"
)

func TestApplicationAfterNative(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	cfg := readiness.Object{"strategy": "manual_tcp", "tcp": readiness.Object{"host": "127.0.0.1", "port": json.Number(strconv.Itoa(listener.Addr().(*net.TCPAddr).Port))}, "attempt_timeout_seconds": json.Number("1")}
	executor := readiness.Object{"health_check": cfg}
	service := readiness.Object{"service": "api", "status": "healthy"}
	sample := readiness.Object{"outcome": "healthy", "pod_stability": "same", "services": []any{service}}
	probe := WithApplication(func(context.Context, readiness.Object, readiness.Object) (readiness.Object, error) {
		return sample, nil
	})
	ctx := t.Context()
	result, err := probe(ctx, executor, nil)
	if err != nil {
		t.Fatal(err)
	}
	var cases map[string]readiness.Object
	if path := os.Getenv("RT_APPLICATION_TCP"); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(raw, &cases); err != nil || len(cases) != 4 {
			t.Fatal(err, len(cases))
		}
	}
	check := func(key string, got readiness.Object) {
		t.Helper()
		if cases != nil && !reflect.DeepEqual(got, cases[key]) {
			t.Fatalf("%s: got %v want %v", key, got, cases[key])
		}
	}
	check("open", result)
	rows := result["services"].([]any)
	if result["outcome"] != "healthy" || len(rows) != 2 || !reflect.DeepEqual(rows[0], service) || rows[1].(readiness.Object)["message"] != "probe_passed" {
		t.Fatal(result)
	}
	listener.(*net.TCPListener).SetDeadline(time.Now().Add(time.Second))
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	listener.Close()
	result, err = probe(ctx, executor, nil)
	if err != nil || result["outcome"] != "pending" || result["message"] != "probe_connection_refused" || result["pod_stability"] != "same" || sample["outcome"] != "healthy" {
		t.Fatal(result, err)
	}
	check("closed", result)
	c, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = probe(c, executor, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, strategy := range []string{"none", "runtime_native", "helm_status", "auto", "http", "manual_http", "tcp", "invalid"} {
		cfg["strategy"] = strategy
		want := "unsupported"
		if strategy == "none" || strategy == "runtime_native" || strategy == "helm_status" {
			want = "healthy"
		}
		r, e := probe(ctx, executor, nil)
		if e != nil || r["outcome"] != want {
			t.Fatal(strategy, r, e)
		}
	}
	cfg["strategy"] = "manual_tcp"
	cfg["tcp"] = nil
	if _, err = probe(ctx, executor, nil); !errors.Is(err, readiness.ErrObservation) {
		t.Fatal(err)
	}
	for _, status := range []string{"pending", "unhealthy"} {
		sample["outcome"] = status
		r, e := probe(ctx, executor, nil)
		check(status, r)
		if e != nil || !reflect.DeepEqual(r, sample) {
			t.Fatal(r, e)
		}
	}
}
