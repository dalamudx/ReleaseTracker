package credentials

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
)

type RepositoryOption struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Instance string `json:"instance,omitempty"`
	Registry string `json:"registry,omitempty"`
}

type RepositoryAddress struct {
	Type    string `json:"type"`
	Address string `json:"address"`
	Count   int    `json:"count"`
}

type RepositoryDirectory struct {
	Items     []RepositoryOption  `json:"items"`
	Addresses []RepositoryAddress `json:"addresses"`
}

func HasInstance(kind string) bool {
	switch kind {
	case "github_enterprise", "gitlab", "gitea", "forgejo", "docker", "helm":
		return true
	}
	return false
}

// RepositoryBase preserves deployment prefixes; a registry is only a host and port.
func RepositoryBase(kind, raw string, authenticated bool) (string, error) {
	bad := BadInput("Invalid repository address; credentials require HTTPS")
	raw = strings.TrimSpace(raw)
	registry := kind == "container" || kind == "docker"
	if registry && !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	if kind == "github" || kind == "github_enterprise" {
		return discovery.GitHubInstance(raw)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, "?#\\") || strings.HasSuffix(u.Host, ":") || (u.Scheme != "https" && (authenticated || registry || u.Scheme != "http")) {
		return "", bad
	}
	host := strings.ToLower(u.Host)
	if p := u.Port(); p != "" {
		port, err := strconv.ParseUint(p, 10, 16)
		if err != nil || port == 0 {
			return "", bad
		}
		if !registry && (port == 443 && u.Scheme == "https" || port == 80 && u.Scheme == "http") {
			host = strings.TrimSuffix(host, ":"+p)
		}
	}
	if registry {
		if u.EscapedPath() != "" && u.EscapedPath() != "/" {
			return "", bad
		}
		return host, nil
	}
	for _, part := range strings.Split(u.Path, "/") {
		if part == "." || part == ".." {
			return "", bad
		}
	}
	return u.Scheme + "://" + host + strings.TrimRight(u.EscapedPath(), "/"), nil
}

func ValidateRepository(c *Credential, previous *Credential) error {
	if previous != nil && previous.Type != c.Type && (HasInstance(previous.Type) || HasInstance(c.Type) || previous.Type == "github") {
		return BadInput("Create a separate credential for a different provider")
	}
	if c.Type == "github" {
		if previous == nil || previous.Secrets["registry"] != nil {
			c.Secrets["registry"] = "ghcr.io"
		}
		return nil
	}
	if !HasInstance(c.Type) {
		return nil
	}
	instance, ok := c.Secrets["instance"].(string)
	if _, present := c.Secrets["instance"]; present && (!ok || strings.TrimSpace(instance) == "") {
		return BadInput("Invalid repository address")
	}
	if instance == "" {
		if c.Type == "github_enterprise" || previous != nil && previous.Secrets["instance"] != nil || c.Secrets["registry"] != nil {
			return BadInput("Repository address is required")
		}
		return nil // Unbound credentials created by older clients.
	}
	base, err := RepositoryBase(c.Type, instance, true)
	if err != nil {
		return BadInput("Invalid repository address; credentials require HTTPS")
	}
	if c.Type == "github_enterprise" && (base == "https://github.com" || strings.TrimSpace(c.Token) == "") {
		return BadInput("GitHub Enterprise Server requires an HTTPS instance and token")
	}
	c.Secrets["instance"] = base
	if c.Type == "gitlab" {
		registry, ok := c.Secrets["registry"].(string)
		if !ok && c.Secrets["registry"] != nil {
			return BadInput("Invalid registry address")
		}
		if base == "https://gitlab.com" {
			registry = "registry.gitlab.com"
		}
		if registry != "" {
			value, err := RepositoryBase("container", registry, true)
			if err != nil {
				return err
			}
			c.Secrets["registry"] = value
		} else {
			delete(c.Secrets, "registry")
		}
	}
	if previous != nil && previous.Secrets["instance"] != nil {
		registryChanged := c.Type == "gitlab" && previous.Secrets["registry"] != nil && c.Secrets["registry"] != nil && c.Secrets["registry"] != previous.Secrets["registry"]
		if previous.Secrets["instance"] == base && !registryChanged {
			return nil
		}
		if c.Type == "docker" {
			password, _ := c.Secrets["password"].(string)
			if strings.TrimSpace(password) == "" || password == previous.Secrets["password"] {
				return BadInput("A different registry requires a new password")
			}
		} else if c.Token == previous.Token || strings.TrimSpace(c.Token) == "" {
			return BadInput("A different instance requires a new token")
		}
	}
	return nil
}
