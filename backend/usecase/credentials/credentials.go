package credentials

import (
	"errors"
	"sort"
	"strings"

	"golang.org/x/crypto/ssh"
)

var (
	ErrNotFound         = errors.New("Credential not found")
	ErrNameExists       = errors.New("Credential name already exists")
	ErrInvalidInput     = errors.New("Invalid credential")
	ErrInUse            = errors.New("Credential is in use and cannot be deleted")
	ErrKeyRotationInput = errors.New("Invalid key rotation request")
)

type ValidationError struct {
	Detail string
}

func (e *ValidationError) Error() string { return e.Detail }
func (e *ValidationError) Unwrap() error { return ErrInvalidInput }

func BadInput(detail string) error { return &ValidationError{Detail: detail} }

var validTypes = map[string]bool{
	"github":             true,
	"gitlab":             true,
	"gitea":              true,
	"forgejo":            true,
	"gitee":              true,
	"gitcode":            true,
	"cnb":                true,
	"github_enterprise":  true,
	"helm":               true,
	"docker":             true,
	"docker_runtime":     true,
	"podman_runtime":     true,
	"kubernetes_runtime": true,
	"portainer_runtime":  true,
	"ssh":                true,
}

func IsValidType(t string) bool { return validTypes[t] }

type Credential struct {
	ID          int64          `json:"id"`
	Name        string         `json:"name"`
	Type        string         `json:"type"`
	Token       string         `json:"token"`
	Secrets     map[string]any `json:"secrets"`
	Description *string        `json:"description"`
	CreatedAt   string         `json:"created_at"`
	UpdatedAt   string         `json:"updated_at"`
}

type Serialized struct {
	ID                          int64          `json:"id"`
	Name                        string         `json:"name"`
	Type                        string         `json:"type"`
	Token                       string         `json:"token"`
	Secrets                     map[string]any `json:"secrets"`
	SecretKeys                  []string       `json:"secret_keys"`
	AuthMethod                  any            `json:"auth_method,omitempty"`
	HasAuthMethod               bool           `json:"-"`
	Description                 *string        `json:"description"`
	CreatedAt                   string         `json:"created_at"`
	UpdatedAt                   string         `json:"updated_at"`
	DeploymentEnvironmentsCount int            `json:"deployment_environments_count"`
	ReferenceCounts             map[string]int `json:"reference_counts"`
}

func NormalizeTokenSecret(c *Credential) {
	if c.Secrets == nil {
		c.Secrets = map[string]any{}
	}
	if c.Token != "" {
		c.Secrets["token"] = c.Token
	}
	if c.Token == "" {
		if tok, ok := c.Secrets["token"].(string); ok {
			c.Token = tok
		}
	}
}

func MaskSecretValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			out[k] = MaskSecretValue(item)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = MaskSecretValue(item)
		}
		return out
	case string:
		runes := []rune(x)
		if len(runes) > 8 {
			return string(runes[:4]) + "..." + string(runes[len(runes)-4:])
		}
		return "****"
	default:
		return v
	}
}

func Serialize(c Credential, runtimeCount int, refCounts map[string]int) map[string]any {
	keys := make([]string, 0, len(c.Secrets))
	for k := range c.Secrets {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	token := ""
	if c.Token != "" {
		token = MaskSecretValue(c.Token).(string)
	}
	maskedSecrets := MaskSecretValue(c.Secrets).(map[string]any)
	out := map[string]any{
		"id":                            c.ID,
		"name":                          c.Name,
		"type":                          c.Type,
		"token":                         token,
		"secrets":                       maskedSecrets,
		"secret_keys":                   keys,
		"description":                   c.Description,
		"created_at":                    c.CreatedAt,
		"updated_at":                    c.UpdatedAt,
		"deployment_environments_count": runtimeCount,
		"reference_counts":              refCounts,
	}
	if HasInstance(c.Type) {
		if value, _ := c.Secrets["instance"].(string); value != "" {
			if base, err := RepositoryBase(c.Type, value, true); err == nil {
				maskedSecrets["instance"] = base
			}
		}
		if value, _ := c.Secrets["registry"].(string); c.Type == "gitlab" && value != "" {
			if base, err := RepositoryBase("container", value, true); err == nil {
				maskedSecrets["registry"] = base
			}
		}
	}
	if c.Type == "ssh" {
		out["token"] = ""
		sshMasked := make(map[string]any, len(c.Secrets))
		for k := range c.Secrets {
			sshMasked[k] = "****"
		}
		out["secrets"] = sshMasked
		out["auth_method"] = c.Secrets["auth_method"]
	}
	return out
}

func ValidateSSHSecrets(secrets map[string]any) error {
	allowed := map[string]bool{
		"auth_method": true,
		"password":    true,
		"private_key": true,
		"passphrase":  true,
	}
	for k, v := range secrets {
		if !allowed[k] {
			return BadInput("Unknown SSH credential fields")
		}
		s, ok := v.(string)
		if !ok || len(s) > 65536 {
			return BadInput("SSH credential fields must be bounded strings")
		}
	}
	method, _ := secrets["auth_method"].(string)
	if method != "password" && method != "private_key" {
		return BadInput("SSH auth_method must be password or private_key")
	}
	required := "password"
	if method == "private_key" {
		required = "private_key"
	}
	reqVal, _ := secrets[required].(string)
	if reqVal == "" {
		return BadInput("SSH credential requires " + required)
	}
	if method == "private_key" {
		passphrase, _ := secrets["passphrase"].(string)
		var err error
		if passphrase != "" {
			_, err = ssh.ParsePrivateKeyWithPassphrase([]byte(reqVal), []byte(passphrase))
		} else {
			_, err = ssh.ParsePrivateKey([]byte(reqVal))
		}
		if err != nil {
			return BadInput("Invalid SSH private key or passphrase")
		}
	}
	return nil
}

type References struct {
	DeploymentEnvironments  []map[string]any `json:"deployment_environments"`
	AggregateTrackerSources []map[string]any `json:"aggregate_tracker_sources"`
	Trackers                []map[string]any `json:"trackers"`
}

func (r References) Counts() map[string]int {
	return map[string]int{
		"deployment_environments":   len(r.DeploymentEnvironments),
		"aggregate_tracker_sources": len(r.AggregateTrackerSources),
		"trackers":                  len(r.Trackers),
	}
}

func (r References) HasAny() bool {
	return len(r.DeploymentEnvironments) > 0 || len(r.AggregateTrackerSources) > 0 || len(r.Trackers) > 0
}

type InUseError struct {
	References References
	Counts     map[string]int
}

func (e *InUseError) Error() string { return ErrInUse.Error() }
func (e *InUseError) Unwrap() error { return ErrInUse }

type UpdatePatch struct {
	Type           *string
	Token          *string
	HasToken       bool
	Secrets        map[string]any
	HasSecrets     bool
	Description    *string
	HasDescription bool
}

type SecurityKeyState struct {
	Configured  bool   `json:"configured"`
	Fingerprint string `json:"fingerprint"`
}

type JwtSecretState struct {
	SecurityKeyState
	ActiveSessions int `json:"active_sessions"`
}

type EncryptionKeyState struct {
	SecurityKeyState
	Inventory          map[string]int `json:"inventory"`
	UndecryptableCount int            `json:"undecryptable_count"`
}

type SecurityKeysStatus struct {
	JWTSecret     JwtSecretState     `json:"jwt_secret"`
	EncryptionKey EncryptionKeyState `json:"encryption_key"`
}

type JwtRotationResult struct {
	Fingerprint         string `json:"fingerprint"`
	InvalidatedSessions int64  `json:"invalidated_sessions"`
	RequiresReauth      bool   `json:"requires_reauth"`
}

type EncryptionRotationResult struct {
	Fingerprint          string         `json:"fingerprint"`
	Inventory            map[string]int `json:"inventory"`
	Rotated              map[string]int `json:"rotated"`
	PlaintextReencrypted int            `json:"plaintext_reencrypted"`
	UndecryptableCount   int            `json:"undecryptable_count"`
}

func KeyRotationBadInput(detail string) error {
	return &rotationError{detail: strings.TrimSpace(detail)}
}

type rotationError struct{ detail string }

func (e *rotationError) Error() string { return e.detail }
func (e *rotationError) Unwrap() error { return ErrKeyRotationInput }
