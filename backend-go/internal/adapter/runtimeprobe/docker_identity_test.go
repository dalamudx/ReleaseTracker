package runtimeprobe

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

func TestReleasedDockerIdentity(t *testing.T) {
	file := os.Getenv("RT_DOCKER_IDENTITY")
	if file == "" {
		t.Skip("requires docker-identity oracle")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name          string
		Info, Version json.RawMessage
		Config        map[string]any
		Credential    *int64
		Identity      *struct {
			ID string `json:"daemon_id"`
		}
		VersionReads int `json:"version_reads"`
	}
	if json.Unmarshal(b, &cases) != nil || len(cases) != 10 {
		t.Fatal("invalid identity oracle")
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			e, err := NewEngine(runtimeconn.Material{Kind: "docker", Config: tc.Config, CredentialID: tc.Credential})
			if err != nil {
				t.Fatal(err)
			}
			versionReads := 0
			e.client.Transport = stackIdentityWire(func(r *http.Request) (*http.Response, error) {
				var raw json.RawMessage
				switch r.URL.Path {
				case "/info":
					raw = tc.Info
				case "/version":
					raw = tc.Version
					versionReads++
				default:
					t.Fatalf("unexpected identity route: %s", r.URL.Path)
				}
				if r.Method != "GET" {
					t.Fatal(r.Method)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
			})
			id, err := e.DockerDaemonID(t.Context())
			if (err != nil) != (tc.Identity == nil) || tc.Identity != nil && id != tc.Identity.ID || tc.VersionReads != versionReads {
				t.Fatal("daemon identity or requests differ", err)
			}
		})
	}
}
