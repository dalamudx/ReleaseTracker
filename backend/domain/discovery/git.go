package discovery

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
)

func IsGit(kind string) bool {
	switch kind {
	case "github", "gitlab", "gitea", "forgejo", "gitee", "gitcode", "cnb":
		return true
	}
	return false
}

// GitHubInstance returns the web origin, not the REST or GraphQL endpoint.
func GitHubInstance(instance string) (string, error) {
	if instance == "" {
		return "https://github.com", nil
	}
	u, err := url.Parse(instance)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(instance, "#") || (u.EscapedPath() != "" && u.EscapedPath() != "/") || strings.HasSuffix(u.Host, ":") {
		return "", errors.New("invalid GitHub instance")
	}
	host := strings.ToLower(u.Host)
	if p := u.Port(); p != "" {
		port, err := strconv.ParseUint(p, 10, 16)
		if err != nil || port == 0 {
			return "", errors.New("invalid GitHub instance port")
		}
		if port == 443 {
			host = strings.TrimSuffix(host, ":"+p)
		}
	}
	return "https://" + host, nil
}
