package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/policy"
)

const sourceRedirectsSQL = `COALESCE((SELECT value='true' FROM settings WHERE key='` + policy.SourceRedirectsKey + `'),0)`

// DiscoverySource reads a single enabled source and its own named credential in one SQLite snapshot.
// In particular the tracker-level credential is NOT a fallback for an aggregate source.
func (q *Queue) DiscoverySource(ctx context.Context, id int64) (discovery.Source, error) {
	return q.discoverySource(ctx, id, q.db.QueryRowContext)
}
func (q *Queue) discoverySource(ctx context.Context, id int64, query func(context.Context, string, ...any) *sql.Row) (discovery.Source, error) {
	var s discovery.Source
	var config, notes string
	var name, kind, token, secrets sql.NullString
	var seconds int
	err := query(ctx, `SELECT s.source_type,s.source_key,a.release_notes_config,s.source_config,COALESCE(s.credential_name,''),c.name,c.type,c.token,c.secrets,COALESCE(t.fetch_limit,10),COALESCE(t.fetch_timeout,15),COALESCE(t.fallback_tags,0),COALESCE(t.github_fetch_mode,'rest_first'),`+sourceRedirectsSQL+`
 FROM aggregate_tracker_sources s JOIN aggregate_trackers a ON a.id=s.aggregate_tracker_id LEFT JOIN trackers t ON t.name=a.name LEFT JOIN credentials c ON c.name=s.credential_name AND s.credential_name<>'' WHERE s.id=? AND s.enabled=1 AND a.enabled=1`, id).Scan(&s.Kind, &s.Key, &notes, &config, &s.CredentialName, &name, &kind, &token, &secrets, &s.Limit, &seconds, &s.FallbackTags, &s.Mode, &s.AllowRedirects)
	if err != nil {
		return discovery.Source{}, err
	}
	return q.configureSource(s, config, notes, seconds, name, kind, token, secrets)
}

func (q *Queue) configureSource(s discovery.Source, config, notes string, seconds int, name, kind, token, secrets sql.NullString) (discovery.Source, error) {
	var err error
	if err = json.Unmarshal([]byte(notes), &s.Notes); err != nil {
		return discovery.Source{}, errors.New("invalid_release_notes_config")
	}
	if seconds <= 0 || int64(seconds) > int64((1<<63-1)/time.Second) || s.Limit <= 0 {
		return discovery.Source{}, errors.New("invalid_source_policy")
	}
	s.Timeout = time.Duration(seconds) * time.Second
	var options struct {
		Repo, Instance, Project, Chart, Registry, Image string
		Mode                                            string `json:"fetch_mode"`
		FallbackTags                                    *bool  `json:"fallback_tags"`
		GitMode                                         string `json:"git_mode"`
	}
	if json.Unmarshal([]byte(config), &options) != nil {
		return discovery.Source{}, errors.New("invalid_source_config")
	}
	s.Repo, s.Registry, s.Image = options.Repo, options.Registry, options.Image
	s.Instance, s.Project, s.Chart = options.Instance, options.Project, options.Chart
	if options.Mode != "" {
		s.Mode = options.Mode
	}
	if options.FallbackTags != nil {
		s.FallbackTags = *options.FallbackTags
	}
	switch options.GitMode {
	case "":
	case "release_first", "releases", "tags":
		s.TagsOnly = options.GitMode == "tags"
		s.FallbackTags = options.GitMode == "release_first"
	default:
		return discovery.Source{}, errors.New("invalid_source_config")
	}
	if !name.Valid {
		return s, nil
	}
	address := s.Instance
	if s.Kind == "container" {
		address = s.Registry
	} else if s.Kind == "helm" {
		address = s.Repo
	}
	if err := q.checkSourceCredential(s.Kind, address, kind.String, secrets.String); err != nil {
		return discovery.Source{}, err
	}
	decrypt := func(v string) (string, error) {
		if !strings.HasPrefix(v, "gAAAAA") {
			return v, nil
		}
		plain, err := decryptFernet(v, q.key)
		return string(plain), err
	}
	c := new(discovery.Credential)
	if c.Token, err = decrypt(token.String); err != nil {
		return discovery.Source{}, err
	}
	if s.Kind == "container" && secrets.String != "" {
		var fields map[string]json.RawMessage
		if json.Unmarshal([]byte(secrets.String), &fields) != nil {
			return discovery.Source{}, errPair
		}
		for key, dst := range map[string]*string{"username": &c.Username, "password": &c.Password} {
			var value string
			if json.Unmarshal(fields[key], &value) == nil {
				if *dst, err = decrypt(value); err != nil {
					return discovery.Source{}, err
				}
			}
		}
	}
	s.Credential = c
	return s, nil
}
