package controller

import (
	"errors"
	uc "github.com/dalamudx/ReleaseTracker/backend-go/usecase/webhook"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
)

// Register only on a write-enabled instance. The frozen preview must not open a queue.
func RepositoryWebhook(r *uc.Receiver) gin.HandlerFunc {
	return func(c *gin.Context) {
		const max = 1 << 20
		bad := func(n int, msg string) { c.JSON(n, gin.H{"detail": msg}) }
		if c.Request.ContentLength > max {
			bad(413, "Webhook payload is too large")
			return
		}
		body, e := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, max))
		if e != nil {
			var big *http.MaxBytesError
			if errors.As(e, &big) {
				bad(413, "Webhook payload is too large")
			} else {
				bad(400, "Invalid request body")
			}
			return
		}
		receipt, e := r.Receive(c.Request.Context(), c.Param("hook_id"), c.Request.Header.Get, body)
		if e != nil {
			var status int
			switch e {
			case uc.Missing:
				status = 404
			case uc.Signature:
				status = 401
			case uc.Invalid, uc.ObjectRequired:
				status = 400
			case uc.Mismatch:
				status = 403
			case uc.Conflict:
				status = 409
			case uc.Changed:
				status = 503
			case uc.Limited:
				status = 429
				c.Header("Retry-After", "60")
			case uc.Full:
				status = 429
				c.Header("Retry-After", "30")
			default:
				bad(500, "Internal server error")
				return
			}
			bad(status, e.Error())
			return
		}
		status := 200
		if receipt.State == "queued" {
			status = 202
		}
		c.JSON(status, receipt)
	}
}
