package recovery

import (
	"encoding/json"
)

// Match contiguous equal blocks (first left/right match wins, as in SequenceMatcher with autojunk off). Bound work on repetitive untrusted lists; never sign a partial diff.
func listChanges(a, b []any, visit func(int, any, bool, any, bool)) bool {
	if len(a)+len(b) > 8192 {
		return false
	}
	keys := func(v []any) []string {
		out := make([]string, len(v))
		for i, x := range v {
			raw, _ := json.Marshal(x)
			out[i] = string(raw)
		}
		return out
	}
	ak, bk := keys(a), keys(b)
	positions := map[string][]int{}
	for j, k := range bk {
		positions[k] = append(positions[k], j)
	}
	budget := 1_000_000
	var diff func(int, int, int, int) bool
	diff = func(lo, hi, start, end int) bool {
		ii, jj, length := lo, start, 0
		prev := map[int]int{}
		for i := lo; i < hi; i++ {
			next := map[int]int{}
			for _, j := range positions[ak[i]] {
				budget--
				if budget < 0 {
					return false
				}
				if j < start {
					continue
				}
				if j >= end {
					break
				}
				n := prev[j-1] + 1
				next[j] = n
				if n > length {
					ii, jj, length = i-n+1, j-n+1, n
				}
			}
			prev = next
		}
		if length > 0 {
			return diff(lo, ii, start, jj) && diff(ii+length, hi, jj+length, end)
		}
		for k := 0; k < max(hi-lo, end-start); k++ {
			var l, r any
			ha, hb := lo+k < hi, start+k < end
			if ha {
				l = a[lo+k]
			}
			if hb {
				r = b[start+k]
			}
			visit(start+k, l, ha, r, hb)
		}
		return true
	}
	return diff(0, len(a), 0, len(b))
}
