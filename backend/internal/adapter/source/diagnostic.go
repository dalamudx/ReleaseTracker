package source

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
)

func responseDiagnostic(r *http.Response, secrets ...string) *discovery.UpstreamError {
	d := discovery.UpstreamError{Status: r.StatusCode}
	if r.Body == nil {
		return d.Public()
	}
	const limit = 16 << 10
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil || len(body) > limit {
		return d.Public()
	}
	var payload struct {
		Message, Error, ErrMsg string
		Description            string `json:"error_description"`
		Errors                 []struct{ Code, Message string }
	}
	if json.Unmarshal(body, &payload) != nil {
		if strings.HasPrefix(r.Header.Get("Content-Type"), "text/plain") && !strings.ContainsAny(string(body), "{}[]") {
			d.Message = string(body)
		}
	} else if len(payload.Errors) > 0 {
		d.Code, d.Message = payload.Errors[0].Code, payload.Errors[0].Message
	} else {
		for _, message := range []string{payload.Message, payload.ErrMsg, payload.Description, payload.Error} {
			if message != "" {
				d.Message = message
				break
			}
		}
	}
	return d.Public(secrets...)
}
