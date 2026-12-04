package source

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/discovery"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestReleasedChangelog(t *testing.T) {
	raw, e := os.ReadFile("../../../compat/changelog/release.json")
	if e != nil {
		t.Fatal(e)
	}
	var cases []struct {
		Name, Kind       string
		Config           discovery.NotesConfig
		Input, Body, URL *string
		Warning          bool
		Calls            []struct{ URL, Accept, Auth string }
	}
	if e = json.Unmarshal(raw, &cases); e != nil || len(cases) != 20 {
		t.Fatal(len(cases), e)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			s := discovery.Source{Kind: c.Kind, Key: "notes", Notes: c.Config, Repo: "org/repo", Project: "org/sub/project", Credential: &discovery.Credential{Token: "fixture"}}
			if c.Kind != "github" {
				s.Instance = "https://" + c.Kind + ".invalid"
			}
			if c.Name == "other-source" {
				s.Key = "other"
			}
			orig, link := "original", "https://example.invalid/original"
			r := discovery.Release{Name: "Release", Tag: "v1.2.3", Version: "1.2.3", Body: &orig, Changelog: &link}
			rows := []discovery.Release{r}
			calls := 0
			w, e := ApplyReleaseNotes(t.Context(), s, rows, testTransport(func(req *http.Request) (*http.Response, error) {
				if calls == len(c.Calls) {
					t.Fatal("unexpected request")
				}
				want := c.Calls[calls]
				calls++
				auth := req.Header.Get("Authorization")
				if auth == "" {
					auth = req.Header.Get("PRIVATE-TOKEN")
				}
				if req.Method != "GET" || req.URL.String() != want.URL || req.Header.Get("Accept") != want.Accept || auth != want.Auth {
					t.Fatal(req.URL, want.URL, req.Header.Get("Accept"))
				}
				if c.Kind == "github" && req.Header.Get("X-GitHub-Api-Version") != "2022-11-28" {
					t.Fatal("missing version")
				}
				if c.Input == nil {
					return response(404, ""), nil
				}
				return response(200, *c.Input), nil
			}))
			r.Body, r.Changelog = c.Body, c.URL
			if e != nil || calls != len(c.Calls) || (len(w) > 0) != c.Warning || !reflect.DeepEqual(rows[0], r) {
				t.Fatalf("calls=%d warnings=%v err=%v release=%+v", calls, w, e, rows[0])
			}
		})
	}
}
func TestNotesBoundaries(t *testing.T) {
	r := discovery.Release{Tag: "v1.2.3", Version: "1.2.3"}
	for _, tmpl := range []string{"{tag:1000000000}", "{tag[999999999999999999999999]}", "{unknown}", "{tag", "{version:💡>8192}"} {
		if _, e := discovery.RenderNotesTemplate(tmpl, r); e == nil {
			t.Fatal(tmpl)
		}
	}
	if got, e := discovery.RenderNotesTemplate("{{{version:.{minor}}}}", r); got != "{1.}" || e != nil {
		t.Fatal(got, e)
	}
	s := discovery.Source{Key: "s", Kind: "gitlab", Project: "p", Notes: discovery.NotesConfig{Source: "custom_changelog", SourceKey: "s"}, Credential: &discovery.Credential{Token: "fixture"}}
	rows := []discovery.Release{r, r}
	n := 0
	w, e := ApplyReleaseNotes(t.Context(), s, rows, testTransport(func(req *http.Request) (*http.Response, error) {
		n++
		if req.URL.Host != "gitlab.com" {
			t.Fatal("credential crossed an origin")
		}
		if n == 1 {
			res := response(302, "")
			res.Header.Set("Location", "https://other.invalid/notes")
			return res, nil
		}
		return response(200, "# 1.2.3\nrecovered"), nil
	}))
	if e != nil || len(w) != 1 || n != 2 || rows[0].Body != nil || rows[1].Body == nil || !strings.Contains(*rows[1].Body, "recovered") {
		t.Fatal(w, e, n)
	}
	ctx, cancel := context.WithCancel(t.Context())
	_, e = ApplyReleaseNotes(ctx, s, rows, testTransport(func(req *http.Request) (*http.Response, error) { cancel(); return nil, ctx.Err() }))
	if !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
