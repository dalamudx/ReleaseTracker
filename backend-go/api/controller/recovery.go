package controller

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
	"strconv"
)

type RecoveryCommands interface {
	PreviewKubeRollback(context.Context, string, int64, int64, recovery.Read) (recovery.Preview, error)
	SubmitKubeRollback(context.Context, string, int64, int64, string, recovery.Read) (recovery.Receipt, error)
}

// RegisterKubeRollback is live-admin only. Never register it on the frozen preview server.
func RegisterKubeRollback(r gin.IRoutes, store RecoveryCommands, read recovery.Read) {
	register := func(path string, preview bool) {
		r.POST(path, func(c *gin.Context) {
			token, ok := sessionToken(c, true)
			if !ok {
				return
			}
			eid, e := strconv.ParseInt(c.Param("id"), 10, 64)
			if e != nil || eid <= 0 {
				c.JSON(400, gin.H{"detail": "Invalid executor ID"})
				return
			}
			var body struct {
				ID          int64  `json:"snapshot_id"`
				Include     bool   `json:"include_diff"`
				Fingerprint string `json:"review_fingerprint"`
			}
			d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 8192))
			d.DisallowUnknownFields()
			e = d.Decode(&body)
			if e != nil && !errors.Is(e, io.EOF) || d.Decode(new(any)) != io.EOF {
				c.JSON(400, gin.H{"detail": "Invalid rollback request"})
				return
			}
			ctx := c.Request.Context()
			if preview {
				var v recovery.Preview
				v, e = store.PreviewKubeRollback(ctx, token, eid, body.ID, read)
				if e == nil {
					if !body.Include {
						v.Diff = nil
					}
					c.JSON(200, v)
					return
				}
			} else {
				var v recovery.Receipt
				v, e = store.SubmitKubeRollback(ctx, token, eid, body.ID, body.Fingerprint, read)
				if e == nil {
					c.JSON(202, v)
					return
				}
			}
			code, detail := 409, recovery.ErrReview.Error()
			switch {
			case errors.Is(e, identity.ErrRevoked) || errors.Is(e, identity.ErrInvalid) || errors.Is(e, identity.ErrExpired) || errors.Is(e, identity.ErrReset):
				code, detail = 401, e.Error()
				c.Header("WWW-Authenticate", "Bearer")
			case errors.Is(e, identity.ErrForbidden):
				code, detail = 403, e.Error()
			case errors.Is(e, identity.ErrUnavailable):
				code, detail = 503, e.Error()
			case errors.Is(e, sql.ErrNoRows):
				code, detail = 404, "Snapshot or executor not found"
			}
			c.JSON(code, gin.H{"detail": detail})
		})
	}
	register("/api/executors/:id/rollback/preview", true)
	register("/api/executors/:id/rollback", false)
}
