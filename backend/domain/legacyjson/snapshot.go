package legacyjson

import (
	"bytes"
	"encoding/json"
	"strings"
)

// SnapshotBytes implements 1.1.19's ensure_ascii=False, sorted, compact snapshot hash. Pass a decoder.UseNumber object, not a re-marshaled API projection.
func SnapshotBytes(v map[string]any) ([]byte, error) {
	var s strings.Builder
	if e := encode(&s, v, true, false); e != nil {
		return nil, e
	}
	var b bytes.Buffer
	if e := json.Compact(&b, []byte(s.String())); e != nil {
		return nil, e
	}
	return b.Bytes(), nil
}
