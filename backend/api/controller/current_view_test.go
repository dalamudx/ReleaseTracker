package controller

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/domain/currentview"
	"github.com/gin-gonic/gin"
)

type latestLimitReader struct {
	currentview.Reader
	limit int
}

func (r *latestLimitReader) Latest(_ context.Context, f currentview.Filter) ([]map[string]any, error) {
	r.limit = f.Limit
	return nil, nil
}

func TestLatestCurrentLimit(t *testing.T) {
	reader := new(latestLimitReader)
	r := gin.New()
	r.GET("/", LatestCurrent(reader))
	for raw, want := range map[string]int{"0": 1, "2_0.00": 20, "99999999999999999999": 100, "-99999999999999999999": 1} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/?limit="+raw, nil))
		if w.Code != 200 || reader.limit != want {
			t.Errorf("limit %s: status %d, got %d, want %d", raw, w.Code, reader.limit, want)
		}
	}
}
