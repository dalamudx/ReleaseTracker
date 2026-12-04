package webhook

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLimit(t *testing.T) {
	var r Receiver
	now := time.Unix(20, 0)
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for range 150 {
		wg.Go(func() {
			if r.allow("a", now) {
				allowed.Add(1)
			}
		})
	}
	wg.Wait()
	if allowed.Load() != 120 || r.allow("a", now.Add(time.Minute-time.Nanosecond)) || !r.allow("b", now) || !r.allow("a", now.Add(time.Minute)) {
		t.Fatal(allowed.Load())
	}
}
