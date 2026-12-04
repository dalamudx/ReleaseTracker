package sqlite

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestReleasedTrackerPages(t *testing.T) {
	dir := os.Getenv("RT_MANAGEMENT_DB")
	if dir == "" {
		t.Skip("requires tracker-management admin response oracle")
	}
	var ref struct {
		Cases []struct {
			Skip, Limit int
			Search      string
			Page        struct {
				Items []trackerPageRow
				Total int
			}
		}
	}
	b, e := os.ReadFile(filepath.Join(dir, "admin.json"))
	if e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(b, &ref); e != nil || len(ref.Cases) != 16 {
		t.Fatal(len(ref.Cases), e)
	}
	ctx := t.Context()
	q, e := OpenPreview(ctx, dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	tx, e := q.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback()
	for _, c := range ref.Cases {
		page, total, e := trackerPage(ctx, tx, c.Skip, c.Limit, c.Search)
		if e != nil || total != c.Page.Total || !slices.Equal(page, c.Page.Items) {
			t.Fatalf("%q skip=%d limit=%d: got %+v/%d %v; want %+v/%d", c.Search, c.Skip, c.Limit, page, total, e, c.Page.Items, c.Page.Total)
		}
	}
}
