package sqlite

import (
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/tasklist"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTaskPageFiltersAndPrivateData(t *testing.T) {
	dir, _ := fixture(t)
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(dir, "releases.db")}).String())
	if err != nil {
		t.Fatal(err)
	}
	seed, err := os.ReadFile("../../compat/taskpage/seed.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(string(seed))
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	p, err := OpenPreview(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	failed, fetch := "failed", "fetch"
	before := int64(11)
	rows, n, err := p.ListTasks(t.Context(), tasklist.Filter{Before: &before, Category: &failed, Kind: &fetch, Search: "  PREVIEW  ", Limit: 1, Offset: 1, IncludeTotal: true})
	if err != nil || n != 3 || len(rows) != 1 || rows[0].ID != 5 {
		t.Fatalf("page: %v total %d, items %d", err, n, len(rows))
	}
	b, err := json.Marshal(rows)
	if err != nil || strings.Contains(string(b), "private-fixture-marker") || len(rows[0].Target) != 3 {
		t.Fatal("invalid public row")
	}
	rows, _, err = p.ListTasks(t.Context(), tasklist.Filter{Search: "%", Limit: 10})
	if err != nil || len(rows) != 1 || rows[0].ID != 6 || string(rows[0].Result) != `{"observed":true}` {
		t.Fatal("literal search or result mapping failed")
	}
	rows, _, err = p.ListTasks(t.Context(), tasklist.Filter{Search: "no match", Limit: 10})
	if err != nil || rows == nil || len(rows) != 0 {
		t.Fatal("empty page must be []")
	}
}
