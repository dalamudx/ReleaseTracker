package trackermgmt

import (
	"fmt"
	"testing"
)

func TestParseConfigSourcePolicy(t *testing.T) {
	for _, tt := range []struct {
		kind, config, extra string
		valid               bool
	}{
		{"github", `{"repo":"owner/name","fallback_tags":false}`, `,"fallback_tags":true`, true},
		{"github", `{"repo":"owner/name","fetch_mode":"rest_first"}`, `,"github_fetch_mode":"graphql_first"`, true},
		{"github", `{"repo":"owner/name"}`, `,"github_fetch_mode":"graphql_first"`, false},
		{"github", `{"repo":"owner/name","fetch_mode":"graphql_first"}`, "", false},
		{"github", `{"repo":"name"}`, "", false},
		{"github", `{"repo":"owner/name","fallback_tags":"false"}`, "", false},
		{"gitlab", `{"project":"group/sub/project"}`, "", true},
		{"gitlab", `{"project":"group/sub/project","instance":"gitlab.com"}`, "", false},
		{"gitea", `{"repo":"team/project"}`, `,"interval":0`, false},
		{"gitea", `{"repo":"team/project"}`, `,"fetch_limit":101`, false},
		{"gitea", `{"repo":"team/project"}`, `,"fetch_timeout":181`, false},
		{"helm", `{"repo":"oci://host/charts","chart":"nginx"}`, "", false},
		{"container", `{"registry":"host:5000","image":"team/app"}`, "", true},
		{"container", `{"registry":"host/path","image":"team/app"}`, "", false},
		{"container", `{"registry":"host","image":"team/app:latest"}`, "", false},
	} {
		raw := fmt.Sprintf(`{"name":"test","primary_changelog_source_key":"s","sources":[{"source_type":%q,"source_key":"s","source_config":%s}]%s}`, tt.kind, tt.config, tt.extra)
		if _, err := ParseConfig([]byte(raw)); (err == nil) != tt.valid {
			t.Errorf("%s: expected valid=%v, got %v", raw, tt.valid, err)
		}
	}
}
