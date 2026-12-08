package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/tasklist"
	"github.com/dalamudx/ReleaseTracker/backend-go/repository/sqlite"
	_ "modernc.org/sqlite"
)

func median(xs []float64) float64 {
	cp := append([]float64(nil), xs...)
	sort.Float64s(cp)
	n := len(cp)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return cp[n/2]
	}
	return (cp[n/2-1] + cp[n/2]) / 2
}

func maxVal(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	m := xs[0]
	for _, x := range xs[1:] {
		if x > m {
			m = x
		}
	}
	return m
}

func roundN(v float64, decimals int) float64 {
	p := 1.0
	for i := 0; i < decimals; i++ {
		p *= 10
	}
	return float64(int64(v*p+0.5)) / p
}

func runReady(startNS int64) error {
	client := &http.Client{Timeout: 500 * time.Millisecond}
	ready := false
	for i := 0; i < 3600; i++ {
		resp, err := client.Get("http://127.0.0.1:8000/api/health/ready")
		if err == nil {
			var body map[string]any
			_ = json.NewDecoder(resp.Body).Decode(&body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK && body["status"] == "ok" {
				ready = true
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !ready {
		return fmt.Errorf("did not become ready")
	}
	elapsedMS := roundN(float64(time.Now().UnixNano()-startNS)/1e6, 2)
	time.Sleep(2 * time.Second)
	raw, err := os.ReadFile("/proc/1/status")
	if err != nil {
		return err
	}
	var rssBytes int64
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				kb, err := strconv.ParseInt(fields[1], 10, 64)
				if err != nil {
					return err
				}
				rssBytes = kb * 1024
			}
			break
		}
	}
	if rssBytes <= 0 {
		return fmt.Errorf("VmRSS not found in /proc/1/status")
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{
		"to_ready_ms":    elapsedMS,
		"idle_rss_bytes": rssBytes,
	})
}

func runWorkload() error {
	dataDir := "/app/backend/data"
	dbPath := filepath.Join(dataDir, "releases.db")
	if _, err := os.Stat(dbPath); err != nil {
		return fmt.Errorf("missing database %s: %w", dbPath, err)
	}
	cpuRaw, err := os.ReadFile("/sys/fs/cgroup/cpu.max")
	if err != nil {
		return err
	}
	cpuMax := strings.TrimSpace(string(cpuRaw))
	parts := strings.Fields(cpuMax)
	if len(parts) != 2 || parts[0] != parts[1] {
		return fmt.Errorf("unexpected cpu.max %q", cpuMax)
	}
	memRaw, err := os.ReadFile("/sys/fs/cgroup/memory.max")
	if err != nil {
		return err
	}
	memMax, err := strconv.ParseInt(strings.TrimSpace(string(memRaw)), 10, 64)
	if err != nil {
		return err
	}
	if memMax != 512*1024*1024 {
		return fmt.Errorf("unexpected memory.max %d", memMax)
	}
	imgBytes, err := strconv.ParseInt(os.Getenv("IMAGE_SIZE"), 10, 64)
	if err != nil {
		return err
	}

	ctx := context.Background()
	q, err := sqlite.OpenQueue(ctx, dataDir)
	if err != nil {
		return err
	}
	t0 := time.Unix(100, 0).UTC()
	for n := 0; n < 512; n++ {
		payload := fmt.Sprintf("{\"n\":%d}", n)
		_, err := q.Enqueue(ctx, sqlite.EnqueueRequest{
			Kind:        "fetch",
			ResourceKey: fmt.Sprintf("fetch:%d", n),
			DedupeKey:   fmt.Sprintf("fetch:%d", n),
			Label:       fmt.Sprintf("benchmark-%d", n),
			TriggerMode: "manual",
			Payload:     json.RawMessage(payload),
		}, t0)
		if err != nil {
			q.Close()
			return fmt.Errorf("enqueue %d: %w", n, err)
		}
	}

	stateQueued := "queued"
	kindFetch := "fetch"
	pageSamples := make([]float64, 0, 30)
	for i := 0; i < 30; i++ {
		start := time.Now()
		items, total, err := q.ListTasks(ctx, tasklist.Filter{
			Limit:        25,
			Offset:       50,
			State:        &stateQueued,
			Kind:         &kindFetch,
			Search:       "benchmark",
			IncludeTotal: true,
		})
		if err != nil {
			q.Close()
			return fmt.Errorf("list tasks: %w", err)
		}
		if len(items) != 25 || total != 512 {
			q.Close()
			return fmt.Errorf("unexpected page len=%d total=%d", len(items), total)
		}
		pageSamples = append(pageSamples, float64(time.Since(start).Nanoseconds())/1e6)
	}

	claimSamples := make([]float64, 0, 30)
	for i := 0; i < 30; i++ {
		start := time.Now()
		claim, err := q.Claim(ctx, "fetch", 60*time.Second, 3)
		if err != nil {
			q.Close()
			return fmt.Errorf("claim %d: %w", i, err)
		}
		if claim == nil || claim.ID <= 0 {
			q.Close()
			return fmt.Errorf("claim %d returned empty", i)
		}
		claimSamples = append(claimSamples, float64(time.Since(start).Nanoseconds())/1e6)
	}
	if err := q.Close(); err != nil {
		return err
	}

	lockSamples := make([]float64, 0, 8)
	dsn := "file:" + dbPath + "?_pragma=busy_timeout(1000)&_pragma=foreign_keys(ON)"
	for i := 0; i < 8; i++ {
		db1, err := sql.Open("sqlite", dsn)
		if err != nil {
			return err
		}
		db2, err := sql.Open("sqlite", dsn)
		if err != nil {
			db1.Close()
			return err
		}
		db1.SetMaxOpenConns(1)
		db2.SetMaxOpenConns(1)

		held := make(chan struct{})
		var wg sync.WaitGroup
		var holdErr error
		wg.Add(1)
		go func() {
			defer wg.Done()
			conn, err := db1.Conn(ctx)
			if err != nil {
				holdErr = err
				close(held)
				return
			}
			defer conn.Close()
			if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
				holdErr = err
				close(held)
				return
			}
			close(held)
			time.Sleep(50 * time.Millisecond)
			_, holdErr = conn.ExecContext(ctx, "COMMIT")
		}()
		<-held
		if holdErr != nil {
			db1.Close()
			db2.Close()
			return holdErr
		}
		conn2, err := db2.Conn(ctx)
		if err != nil {
			wg.Wait()
			db1.Close()
			db2.Close()
			return err
		}
		start := time.Now()
		_, err = conn2.ExecContext(ctx, "BEGIN IMMEDIATE")
		waitedMS := float64(time.Since(start).Nanoseconds()) / 1e6
		if err != nil {
			conn2.Close()
			wg.Wait()
			db1.Close()
			db2.Close()
			return fmt.Errorf("lock attempt %d: %w", i, err)
		}
		_, _ = conn2.ExecContext(ctx, "ROLLBACK")
		conn2.Close()
		wg.Wait()
		db1.Close()
		db2.Close()
		if holdErr != nil {
			return holdErr
		}
		lockSamples = append(lockSamples, waitedMS)
	}

	report := map[string]any{
		"platform":    "x86_64",
		"image":       os.Getenv("IMAGE"),
		"image_bytes": imgBytes,
		"cpu_max":     cpuMax,
		"memory_max":  memMax,
		"tasks": map[string]any{
			"page_ms": map[string]any{
				"median":  roundN(median(pageSamples), 3),
				"max":     roundN(maxVal(pageSamples), 3),
				"samples": len(pageSamples),
			},
			"claim_ms": map[string]any{
				"median":  roundN(median(claimSamples), 3),
				"max":     roundN(maxVal(claimSamples), 3),
				"samples": len(claimSamples),
			},
		},
		"lock": map[string]any{
			"artificial_hold_ms": 50,
			"median_wait_ms":     roundN(median(lockSamples), 3),
			"samples":            len(lockSamples),
		},
	}
	return json.NewEncoder(os.Stdout).Encode(report)
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: go_bench ready <start_ns> | workload")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "ready":
		if len(os.Args) != 3 {
			fmt.Fprintln(os.Stderr, "usage: go_bench ready <start_ns>")
			os.Exit(2)
		}
		startNS, parseErr := strconv.ParseInt(os.Args[2], 10, 64)
		if parseErr != nil {
			err = parseErr
		} else {
			err = runReady(startNS)
		}
	case "workload":
		err = runWorkload()
	default:
		err = fmt.Errorf("unknown subcommand %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
