package source

import (
	"context"
	"crypto/tls"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/outboundhttp"
	uc "github.com/dalamudx/ReleaseTracker/backend/usecase/fetch"
	"net/http"
	"strings"
	"testing"
)

func TestReleaseReaderSafeTransportErrors(t *testing.T) {
	for _, kind := range []string{"github", "gitlab", "gitea", "helm"} {
		for _, tc := range []struct {
			err   error
			code  string
			retry bool
		}{
			{outboundhttp.ErrDestination, "outbound_address_rejected", false},
			{&tls.CertificateVerificationError{Err: errors.New("private fixture detail")}, "security_validation_failed", false},
			{context.DeadlineExceeded, "upstream_timeout", true},
			{errors.New("private connection detail"), "upstream_connection_failed", true},
		} {
			t.Run(kind+"/"+tc.code, func(t *testing.T) {
				read := ReleaseReader(testTransport(func(r *http.Request) (*http.Response, error) {
					if strings.HasSuffix(r.URL.Path, "/tags") {
						t.Fatal("retried a failed release request via tags")
					}
					return nil, tc.err
				}))
				in := uc.Input{Source: discovery.Source{Kind: kind, Repo: "org/test", Project: "org/test", Limit: 1, Mode: "rest_first", FallbackTags: true}}
				if kind == "helm" {
					in.Source.Repo = "https://source.example/charts"
					in.Source.Chart = "demo"
				}
				out, e := read(t.Context(), in)
				if e != nil || out.Failure == nil || out.Failure.Code != tc.code || out.Failure.Retryable != tc.retry || len(out.Batch.Items) != 0 {
					t.Fatal(out, e)
				}
			})
		}
	}
}
