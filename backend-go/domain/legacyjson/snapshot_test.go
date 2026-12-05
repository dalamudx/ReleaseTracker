package legacyjson

import (
	"encoding/json"
	"testing"
)

func TestSnapshotUTF8(t *testing.T) {
	v := map[string]any{"💧": json.Number("-0.0"), "large": json.Number("309485009821345068724781056"), "\u007f<&>": "中\u2028\n\\"}
	b, e := SnapshotBytes(v)
	if e != nil || string(b) != "{\"large\":309485009821345068724781056,\"\u007f<&>\":\"中\u2028\\n\\\\\",\"💧\":-0.0}" {
		t.Fatal("canonical UTF-8 differs", e)
	}
	s, e := Compact(map[string]any{"🧪": "中"})
	if e != nil || s != `{"\ud83e\uddea":"\u4e2d"}` {
		t.Fatal("existing selection encoding changed", e)
	}
}
