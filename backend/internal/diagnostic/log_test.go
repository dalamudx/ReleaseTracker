package diagnostic

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"
)

func TestLiveLevelsApplyToExistingLoggers(t *testing.T) {
	var out bytes.Buffer
	var level slog.LevelVar
	l := New(&out, &level).With("component", "test")
	for _, tc := range []struct {
		setting string
		want    []string
	}{{"debug", []string{"DEBUG", "INFO", "WARNING", "ERROR"}}, {" info ", []string{"INFO", "WARNING", "ERROR"}}, {"WARNING", []string{"WARNING", "ERROR"}}, {"error", []string{"ERROR"}}, {"not-a-level", []string{"INFO", "WARNING", "ERROR"}}} {
		out.Reset()
		level.Set(Level(tc.setting))
		l.Debug("d")
		l.Info("i")
		l.Warn("w")
		l.Error("e")
		dec := json.NewDecoder(&out)
		for _, name := range tc.want {
			var row struct{ Level string }
			if dec.Decode(&row) != nil || row.Level != name {
				t.Fatal("bad mapping", tc.setting, name)
			}
		}
		if dec.More() {
			t.Fatal("unexpected events", tc.setting)
		}
	}
}
