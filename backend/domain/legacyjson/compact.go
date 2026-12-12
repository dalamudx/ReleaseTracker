package legacyjson

import (
	"bytes"
	"encoding/json"
)

// Compact returns Python's sorted ASCII JSON with no separator whitespace. Pass decoded JSON with UseNumber.
func Compact(value any) (string, error) {
	s, e := Sorted(value, true)
	if e != nil {
		return "", e
	}
	var b bytes.Buffer
	e = json.Compact(&b, []byte(s))
	return b.String(), e
}
