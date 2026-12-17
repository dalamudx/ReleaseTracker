package policy

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
)

const (
	CORSOriginsKey       = "system.cors_origins"
	ForwardedAllowIPsKey = "system.forwarded_allow_ips"
	FakeIPSettingKey     = "system.webhook_fake_ip_cidrs"
	FetchRetryKey        = "system.fetch_retry_count"
	TimezoneKey          = "system.timezone"
	LogLevelKey          = "system.log_level"
	BaseURLKey           = "system.base_url"
	SourceRedirectsKey   = "system.oci_registry_redirects_enabled" // Preserve existing settings and backups.
	ReleaseRetentionKey  = "system.release_history_retention_count"
	SnapshotRetentionKey = "system.executor_snapshot_retention_count"
	BackupIntervalKey    = "system.backup_interval_hours"
	BackupRetentionKey   = "system.backup_retention"
)

var (
	ErrReservedSetting = errors.New("Reserved authentication setting")
	ErrRemovedSetting  = errors.New("This backup setting has been removed")
	ErrInvalidSetting  = errors.New("Invalid setting")
)

type SettingError struct {
	Detail string
}

func (e *SettingError) Error() string { return e.Detail }
func (e *SettingError) Unwrap() error { return ErrInvalidSetting }

func badSetting(detail string) error { return &SettingError{Detail: detail} }

type SettingItem struct {
	Key       string  `json:"key"`
	Value     string  `json:"value"`
	UpdatedAt *string `json:"updated_at"`
}

var ReservedKeys = map[string]bool{
	"system.admin_user_id":                 true,
	"system.bootstrap_admin_initialized":   true,
	"system.admin_password_reset_required": true,
	"system.admin_setup_pending":           true,
	"system.admin_oidc_issuer":             true,
	"system.admin_oidc_subject":            true,
	"system.legacy_policy_imported":        true,
	"system.metrics_token_digest":          true,
	"restore.review_required":              true,
}

var RemovedBackupKeys = map[string]bool{
	"system.backup_daily_retention":  true,
	"system.backup_weekly_retention": true,
}

type intBound struct {
	def, low, high int
}

var integerPolicies = map[string]intBound{
	"system.mutation_concurrency":            {1, 1, 3},
	"system.worker_poll_seconds":             {2, 1, 60},
	"system.readiness_pull_grace_seconds":    {1800, 0, 3600},
	"system.runtime_health_interval_seconds": {0, 0, 86400},
}

var backupBounds = map[string]intBound{
	BackupIntervalKey:  {0, 0, 8760},
	BackupRetentionKey: {7, 1, 100},
}

var readinessBounds = map[string]intBound{
	"readiness_timeout_seconds":         {600, 1, 86400},
	"readiness_interval_seconds":        {5, 1, 3600},
	"readiness_attempt_timeout_seconds": {10, 1, 3600},
	"readiness_stable_seconds":          {10, 0, 3600},
}

var PolicyDefaults = map[string]string{
	"system.mutation_concurrency":            "1",
	"system.worker_poll_seconds":             "2",
	"system.readiness_pull_grace_seconds":    "1800",
	"system.runtime_health_interval_seconds": "0",
	"system.online_restore":                  "true",
	"system.pre_migration_backup":            "true",
	CORSOriginsKey:                           "",
	ForwardedAllowIPsKey:                     "127.0.0.1",
}

var BackupDefaults = map[string]string{
	BackupIntervalKey:  "0",
	BackupRetentionKey: "7",
}

var ReadinessDefaults = map[string]string{
	"system.readiness_timeout_seconds":         "600",
	"system.readiness_interval_seconds":        "5",
	"system.readiness_attempt_timeout_seconds": "10",
	"system.readiness_stable_seconds":          "10",
}

var protectedFakeIPBlocks = func() []netip.Prefix {
	list := strings.Fields("0.0.0.0/8 127.0.0.0/8 169.254.0.0/16 224.0.0.0/4 240.0.0.0/4 ::/96 ::ffff:0:0/96 64:ff9b::/96 64:ff9b:1::/48 2002::/16 fe80::/10 ff00::/8 169.254.169.254/32 169.254.170.2/32 100.100.100.200/32 168.63.129.16/32 fd00:ec2::254/128")
	out := make([]netip.Prefix, 0, len(list))
	for _, s := range list {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

func IsProtectedDestination(addr netip.Addr) bool {
	for _, block := range protectedFakeIPBlocks {
		if block.Contains(addr) {
			return true
		}
	}
	return false
}

func isASCIIDecimal(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func ParseFakeIPCIDRs(raw string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	seen := map[netip.Prefix]bool{}
	for _, line := range strings.Split(raw, "\n") {
		entry := strings.TrimSpace(line)
		if entry == "" {
			continue
		}
		if !strings.Contains(entry, "/") || strings.Contains(entry, "%") {
			return nil, badSetting("Enter a network in CIDR notation")
		}
		p, err := netip.ParsePrefix(entry)
		if err != nil || p != p.Masked() {
			return nil, badSetting("Enter a valid canonical CIDR network")
		}
		for _, block := range protectedFakeIPBlocks {
			if block.Overlaps(p) {
				return nil, badSetting("CIDR overlaps a protected destination")
			}
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out, nil
}

func NormalizePolicy(key, value string) (string, error) {
	v := strings.TrimSpace(value)
	if b, ok := integerPolicies[key]; ok {
		if !isASCIIDecimal(v) {
			return "", badSetting(key + " must be an integer")
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < b.low || n > b.high {
			return "", badSetting(fmt.Sprintf("%s must be between %d and %d", key, b.low, b.high))
		}
		if key == "system.runtime_health_interval_seconds" && n > 0 && n < 300 {
			return "", badSetting("Runtime health interval must be 0 or 300–86400 seconds")
		}
		return strconv.Itoa(n), nil
	}
	if key == "system.online_restore" || key == "system.pre_migration_backup" {
		if v != "true" && v != "false" {
			return "", badSetting(key + " must be true or false")
		}
		return v, nil
	}
	var entries []string
	seen := map[string]bool{}
	for _, line := range strings.Split(v, "\n") {
		s := strings.TrimSpace(line)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		entries = append(entries, s)
	}
	if key == ForwardedAllowIPsKey {
		for _, e := range entries {
			if e == "*" && len(entries) > 1 {
				return "", badSetting("Use * alone to trust all proxies")
			}
			if e != "*" {
				if _, err := parseIPOrCIDR(e); err != nil {
					return "", badSetting("Trusted proxies must be IP addresses, CIDRs or *")
				}
			}
		}
		return strings.Join(entries, "\n"), nil
	}
	if key == CORSOriginsKey {
		var out []string
		seenOut := map[string]bool{}
		for _, entry := range entries {
			u, err := url.Parse(entry)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || (u.EscapedPath() != "" && u.EscapedPath() != "/") || strings.ContainsAny(entry, "?#*,\\") || strings.IndexFunc(entry, func(r rune) bool { return unicode.IsSpace(r) || r < 32 }) >= 0 {
				return "", badSetting("CORS requires explicit HTTP(S) origins")
			}
			if p := u.Port(); p != "" {
				if _, err := strconv.ParseUint(p, 10, 16); err != nil {
					return "", badSetting("CORS requires explicit HTTP(S) origins")
				}
			}
			norm := strings.TrimRight(entry, "/")
			if !seenOut[norm] {
				seenOut[norm] = true
				out = append(out, norm)
			}
		}
		return strings.Join(out, "\n"), nil
	}
	return "", badSetting("Unknown instance policy")
}

func parseIPOrCIDR(s string) (netip.Prefix, error) {
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil || p != p.Masked() {
			return netip.Prefix{}, errors.New("invalid cidr")
		}
		return p, nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil || a.Zone() != "" {
		return netip.Prefix{}, errors.New("invalid ip")
	}
	return netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()), nil
}

func NormalizeSettingValue(key, value string) (string, error) {
	if _, ok := PolicyDefaults[key]; ok {
		return NormalizePolicy(key, value)
	}
	norm := strings.TrimSpace(value)
	if key == FakeIPSettingKey {
		nets, err := ParseFakeIPCIDRs(value)
		if err != nil {
			return "", err
		}
		lines := make([]string, len(nets))
		for i, n := range nets {
			lines[i] = n.String()
		}
		return strings.Join(lines, "\n"), nil
	}
	if b, ok := backupBounds[key]; ok {
		if !isASCIIDecimal(norm) {
			return "", badSetting(fmt.Sprintf("%s must be an integer from %d to %d", key, b.low, b.high))
		}
		n, err := strconv.Atoi(norm)
		if err != nil || n < b.low || n > b.high {
			return "", badSetting(fmt.Sprintf("%s must be an integer from %d to %d", key, b.low, b.high))
		}
		return strconv.Itoa(n), nil
	}
	if strings.HasPrefix(key, "system.") {
		field := strings.TrimPrefix(key, "system.")
		if b, ok := readinessBounds[field]; ok {
			if !isASCIIDecimal(norm) {
				return "", badSetting(fmt.Sprintf("%s must be an integer from %d to %d", field, b.low, b.high))
			}
			n, err := strconv.Atoi(norm)
			if err != nil || n < b.low || n > b.high {
				return "", badSetting(fmt.Sprintf("%s must be an integer from %d to %d", field, b.low, b.high))
			}
			return strconv.Itoa(n), nil
		}
	}
	switch key {
	case FetchRetryKey:
		if !isASCIIDecimal(norm) {
			return "", badSetting("Fetch retry count must be an integer from 0 to 10")
		}
		n, err := strconv.Atoi(norm)
		if err != nil || n < 0 || n > 10 {
			return "", badSetting("Fetch retry count must be between 0 and 10")
		}
		return strconv.Itoa(n), nil
	case TimezoneKey:
		tz := norm
		if tz == "" {
			tz = "UTC"
		}
		if _, err := time.LoadLocation(tz); err != nil {
			return "", badSetting("System timezone must be a valid IANA timezone")
		}
		return tz, nil
	case LogLevelKey:
		lvl := strings.ToUpper(norm)
		switch lvl {
		case "DEBUG", "INFO", "WARNING", "ERROR":
			return lvl, nil
		default:
			return "", badSetting("Log level must be DEBUG, INFO, WARNING, or ERROR")
		}
	case BaseURLKey:
		if norm == "" {
			return "", nil
		}
		canon, err := identity.RequireCanonicalHTTPSBaseURL(norm)
		if err != nil {
			return "", badSetting(err.Error())
		}
		return canon, nil
	case SourceRedirectsKey:
		if value != norm || (norm != "true" && norm != "false") {
			return "", badSetting("Source redirects setting must be true or false")
		}
		return norm, nil
	case SnapshotRetentionKey:
		n, err := strconv.Atoi(norm)
		if err != nil {
			return "", badSetting("executor snapshot retention count must be an integer")
		}
		if n < 1 || n > 1000 {
			return "", badSetting("executor snapshot retention count must be between 1 and 1000")
		}
		return strconv.Itoa(n), nil
	case ReleaseRetentionKey:
		n, err := strconv.Atoi(norm)
		if err != nil {
			return "", badSetting("Release history retention count must be an integer")
		}
		if n < 1 || n > 1000 {
			return "", badSetting("Release history retention count must be between 1 and 1000")
		}
		return strconv.Itoa(n), nil
	default:
		return value, nil
	}
}

type InboundPolicy struct {
	CORSOrigins    []string
	TrustAll       bool
	TrustedProxies []netip.Prefix
}

func BuildInboundPolicy(corsRaw, proxyRaw *string) InboundPolicy {
	var pol InboundPolicy
	cStr := PolicyDefaults[CORSOriginsKey]
	if corsRaw != nil {
		if norm, err := NormalizePolicy(CORSOriginsKey, *corsRaw); err == nil {
			cStr = norm
		}
	}
	for _, line := range strings.Split(cStr, "\n") {
		if s := strings.TrimSpace(line); s != "" {
			pol.CORSOrigins = append(pol.CORSOrigins, s)
		}
	}
	pStr := PolicyDefaults[ForwardedAllowIPsKey]
	if proxyRaw != nil {
		if norm, err := NormalizePolicy(ForwardedAllowIPsKey, *proxyRaw); err == nil {
			pStr = norm
		}
	}
	for _, line := range strings.Split(pStr, "\n") {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		if s == "*" {
			pol.TrustAll = true
			pol.TrustedProxies = nil
			break
		}
		if p, err := parseIPOrCIDR(s); err == nil {
			pol.TrustedProxies = append(pol.TrustedProxies, p)
		}
	}
	return pol
}

func (p InboundPolicy) AllowsOrigin(origin string) bool {
	if origin == "" {
		return false
	}
	for _, allowed := range p.CORSOrigins {
		if origin == allowed {
			return true
		}
	}
	return false
}

func (p InboundPolicy) IsTrustedProxy(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	if p.TrustAll {
		return true
	}
	a := addr.Unmap()
	for _, pref := range p.TrustedProxies {
		if pref.Contains(a) {
			return true
		}
	}
	return false
}
