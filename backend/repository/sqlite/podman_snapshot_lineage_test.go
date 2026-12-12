package sqlite

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestReleasedPodmanSnapshotLineage(t *testing.T) {
	dir := os.Getenv("RT_PODMAN_LINEAGE")
	if dir == "" {
		t.Skip("requires podman-lineage oracle")
	}
	b, err := os.ReadFile(filepath.Join(dir, "lineage.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Label, Reason string
		Executor      int64
		Snapshot      fields
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if d.Decode(&cases) != nil || len(cases) != 23 {
		t.Fatal("incomplete lineage oracle")
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(dir, "releases.db"), RawQuery: "mode=ro"}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, c := range cases {
		t.Run(c.Label, func(t *testing.T) {
			got, err := podmanSnapshotLineage(t.Context(), tx, c.Executor, c.Snapshot)
			if err != nil || got != c.Reason {
				t.Fatal(got, err, c.Reason)
			}
		})
	}
}
