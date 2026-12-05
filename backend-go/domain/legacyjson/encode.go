// Package legacyjson reproduces Python's sorted JSON representations used by 1.1.19.
package legacyjson

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Sorted accepts decoded JSON values. Selection fingerprints exclude floating-point inputs.
func Sorted(v any, allowFloat bool) (string, error) {
	var w strings.Builder
	if err := encode(&w, v, allowFloat, true); err != nil {
		return "", err
	}
	return w.String(), nil
}

func quote(w *strings.Builder, s string, ascii bool) {
	w.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '\\':
			w.WriteByte('\\')
			w.WriteRune(r)
		case '\b':
			w.WriteString(`\b`)
		case '\t':
			w.WriteString(`\t`)
		case '\n':
			w.WriteString(`\n`)
		case '\r':
			w.WriteString(`\r`)
		case '\f':
			w.WriteString(`\f`)
		default:
			if r >= 32 && r < 127 {
				w.WriteByte(byte(r))
			} else if !ascii && r >= 32 {
				w.WriteRune(r)
			} else if r <= 0xffff {
				fmt.Fprintf(w, `\u%04x`, r)
			} else {
				a, b := utf16.EncodeRune(r)
				fmt.Fprintf(w, `\u%04x\u%04x`, a, b)
			}
		}
	}
	w.WriteByte('"')
}
func encode(w *strings.Builder, v any, allowFloat, ascii bool) error {
	switch x := v.(type) {
	case nil:
		w.WriteString("null")
	case string:
		quote(w, x, ascii)
	case bool:
		w.WriteString(strconv.FormatBool(x))
	case int:
		w.WriteString(strconv.Itoa(x))
	case int64:
		w.WriteString(strconv.FormatInt(x, 10))
	case json.Number:
		if allowFloat && strings.ContainsAny(string(x), ".eE") {
			f, e := x.Float64()
			if e != nil || math.IsInf(f, 0) || math.IsNaN(f) {
				return fmt.Errorf("invalid JSON float")
			}
			fmtByte := byte('f')
			exp := math.Abs(f)
			if exp != 0 && (exp < 1e-4 || exp >= 1e16) {
				fmtByte = 'e'
			}
			s := strconv.FormatFloat(f, fmtByte, -1, 64)
			if fmtByte == 'f' && !strings.Contains(s, ".") {
				s += ".0"
			}
			w.WriteString(s)
			break
		}
		if !ascii && json.Valid([]byte(x)) && !strings.ContainsAny(string(x), ".eE") {
			if x == "-0" {
				w.WriteByte('0')
			} else {
				w.WriteString(string(x))
			}
			break
		}
		n, err := x.Int64()
		if err != nil {
			return fmt.Errorf("invalid selection integer")
		}
		w.WriteString(strconv.FormatInt(n, 10))
	case []any:
		w.WriteByte('[')
		for i, a := range x {
			if i > 0 {
				w.WriteString(", ")
			}
			if err := encode(w, a, allowFloat, ascii); err != nil {
				return err
			}
		}
		w.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		w.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				w.WriteString(", ")
			}
			quote(w, k, ascii)
			w.WriteString(": ")
			if err := encode(w, x[k], allowFloat, ascii); err != nil {
				return err
			}
		}
		w.WriteByte('}')
	default:
		return fmt.Errorf("unsupported selection value")
	}
	return nil
}
