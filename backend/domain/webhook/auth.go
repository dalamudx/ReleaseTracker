// Package webhook validates repository event evidence before it enters the refresh inbox.
package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
)

func GitLabSigningKey(secret string) ([]byte, bool) {
	key, err := base64.StdEncoding.Strict().DecodeString(strings.TrimPrefix(secret, "whsec_"))
	return key, err == nil && len(key) >= 16 && !strings.ContainsAny(secret, "\r\n")
}

// Lookup returns a case-insensitive header value. No token fallback for a configured signing mode.
func Verify(provider, mode string, secret []byte, header func(string) string, body []byte, now time.Time) bool {
	if len(secret) == 0 {
		return false
	}
	switch mode {
	case "gitlab_token":
		return provider == "gitlab" && hmac.Equal(secret, []byte(header("X-Gitlab-Token")))
	case "gitlab_signing":
		if provider != "gitlab" {
			return false
		}
		stamp, id := header("Webhook-Timestamp"), header("Webhook-Id")
		n, e := strconv.ParseInt(strings.TrimSpace(stamp), 10, 64)
		if e != nil || id == "" || time.Unix(n, 0).Before(now.Add(-5*time.Minute)) || time.Unix(n, 0).After(now.Add(5*time.Minute)) {
			return false
		}
		key, ok := GitLabSigningKey(string(secret))
		if !ok {
			return false
		}
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(id + "." + stamp + "."))
		mac.Write(body)
		want := "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
		for _, part := range strings.Fields(header("Webhook-Signature")) {
			if hmac.Equal([]byte(want), []byte(part)) {
				return true
			}
		}
		return false
	case "hmac":
		mac := hmac.New(sha256.New, secret)
		mac.Write(body)
		want := hex.EncodeToString(mac.Sum(nil))
		var got string
		switch provider {
		case "github":
			want = "sha256=" + want
			got = header("X-Hub-Signature-256")
		case "gitea":
			got = header("X-Gitea-Signature")
		case "forgejo":
			got = header("X-Forgejo-Signature")
			if got == "" {
				got = header("X-Gitea-Signature")
			}
		default:
			return false
		}
		return hmac.Equal([]byte(got), []byte(want))
	default:
		return false
	}
}

func Digest(body []byte) string { d := sha256.Sum256(body); return hex.EncodeToString(d[:]) }
func DeliveryKey(provider string, header func(string) string, bodyHash string) string {
	var names []string
	switch provider {
	case "github":
		names = []string{"X-Github-Delivery"}
	case "gitlab":
		names = []string{"Webhook-Id", "X-Gitlab-Event-Uuid", "X-Gitlab-Webhook-Uuid"}
	case "gitea":
		names = []string{"X-Gitea-Delivery"}
	case "forgejo":
		names = []string{"X-Forgejo-Delivery", "X-Gitea-Delivery"}
	}
	for _, k := range names {
		if v := header(k); v != "" {
			return "id:" + Digest([]byte(v))
		}
	}
	return "body:" + bodyHash
}
