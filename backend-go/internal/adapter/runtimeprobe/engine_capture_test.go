package runtimeprobe

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestReleasedEngineCapture(t *testing.T) {
	file := os.Getenv("RT_ENGINE_CAPTURE")
	if file == "" {
		t.Skip("requires engine-capture oracle")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Kind, Name          string
		Container, Snapshot map[string]any
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if d.Decode(&cases) != nil || len(cases) != 16 {
		t.Fatal("invalid capture oracle")
	}
	for _, c := range cases {
		t.Run(c.Kind+"/"+c.Name, func(t *testing.T) {
			before, _ := json.Marshal(c.Container)
			got, err := captureHostConfig(c.Container)
			after, _ := json.Marshal(c.Container)
			if !bytes.Equal(before, after) {
				t.Fatal("capture changed inspect input")
			}
			if (err != nil) != (c.Snapshot == nil) || err == nil && !reflect.DeepEqual(got, c.Snapshot["host_config"]) {
				t.Fatal("captured host configuration differs", err)
			}
		})
	}
}
