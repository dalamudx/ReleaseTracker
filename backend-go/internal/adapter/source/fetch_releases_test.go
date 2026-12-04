package source

import (
	"context"
	"crypto/tls"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/discovery"
	uc "github.com/dalamudx/ReleaseTracker/backend-go/usecase/fetch"
	"net/http"
	"testing"
)

func TestReleaseReaderSafeTransportErrors(t *testing.T) {
	for _, kind := range []string{"github", "gitea", "helm"} {
		for _, tc := range []struct {
			err   error
			code  string
			retry bool
		}{{&tls.CertificateVerificationError{Err: errors.New("private fixture detail")}, "security_validation_failed", false}, {context.DeadlineExceeded, "upstream_timeout", true}, {errors.New("private connection detail"), "upstream_connection_failed", true}} {
			t.Run(kind+"/"+tc.code, func(t *testing.T) {
				read := ReleaseReader(testTransport(func(*http.Request) (*http.Response, error) { return nil, tc.err }))
				in := uc.Input{Source: discovery.Source{Kind: kind, Repo: "org/test", Limit: 1, Mode: "rest_first"}}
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
