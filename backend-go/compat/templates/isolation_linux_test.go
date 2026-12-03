//go:build linux

package templates_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"testing"
	"time"
)

// Same Go test executable, separate address space. Never render external input here.
func TestResourceChild(t *testing.T) {
	mode := os.Getenv("RT_M0_CHILD")
	if mode == "" {
		t.Skip("child only")
	}
	for resource, limit := range map[int]uint64{syscall.RLIMIT_CPU: 2, syscall.RLIMIT_DATA: 256 << 20, syscall.RLIMIT_CORE: 0} {
		if err := syscall.Setrlimit(resource, &syscall.Rlimit{Cur: limit, Max: limit}); err != nil {
			os.Exit(70)
		}
	}
	fmt.Fprintln(os.Stderr, "limited")
	switch mode {
	case "wall":
		time.Sleep(30 * time.Second)
		os.Exit(71)
	case "cpu":
		for {
			runtime.Gosched()
		}
	case "memory":
		var blocks [][]byte
		for i := 0; i < 40; i++ {
			b := make([]byte, 8<<20)
			for n := 0; n < len(b); n += 4096 {
				b[n] = 1
			}
			blocks = append(blocks, b)
		}
		runtime.KeepAlive(blocks)
		os.Exit(72)
	case "render":
		data, err := io.ReadAll(io.LimitReader(os.Stdin, 512001))
		if err != nil || len(data) > 512000 {
			os.Exit(64)
		}
		var x example
		d := json.NewDecoder(bytes.NewReader(data))
		d.UseNumber()
		if d.Decode(&x) != nil {
			os.Exit(64)
		}
		numbers(x.Data)
		result, err := render(x)
		if err != nil {
			os.Exit(65)
		}
		fmt.Print(result)
		os.Exit(0)
	default:
		os.Exit(73)
	}
}

func TestResourceIsolation(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run := func(mode string, input []byte) (string, string, int, error) {
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, "-test.run=^TestResourceChild$")
		cmd.Env = []string{"RT_M0_CHILD=" + mode, "GOMAXPROCS=1"}
		cmd.Stdin = bytes.NewReader(input)
		var out, diag bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &diag
		err := cmd.Run()
		if cmd.ProcessState == nil {
			t.Fatal(err)
		}
		return out.String(), diag.String(), cmd.ProcessState.ExitCode(), ctx.Err()
	}
	valid := []byte(`{"Field":"body","Source":"{{ value }}","Data":{"value":"baseline"}}`)
	for _, mode := range []string{"memory", "cpu", "wall"} {
		_, diag, code, ctxErr := run(mode, nil)
		if !bytes.HasPrefix([]byte(diag), []byte("limited\n")) {
			t.Fatalf("%s: resource limits not installed", mode)
		}
		switch mode {
		case "wall":
			if !errors.Is(ctxErr, context.DeadlineExceeded) || code != -1 {
				t.Fatalf("wall: %v %d", ctxErr, code)
			}
		case "cpu":
			if ctxErr != nil || code != -1 {
				t.Fatalf("cpu: %v %d", ctxErr, code)
			}
		case "memory":
			if ctxErr != nil || code == 72 || !(bytes.Contains([]byte(diag), []byte("out of memory")) || bytes.Contains([]byte(diag), []byte("cannot allocate memory"))) {
				t.Fatalf("memory limit not demonstrated: %d %v", code, ctxErr)
			}
		}
		out, _, code, ctxErr := run("render", valid)
		if out != "baseline" || code != 0 || ctxErr != nil {
			t.Fatalf("render after %s failed: %d %v", mode, code, ctxErr)
		}
	}
	_, _, code, err := run("render", make([]byte, 512001))
	if code != 64 || err != nil {
		t.Fatalf("input limit: %d %v", code, err)
	}
}
