package controller

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
)

func sessionCookie(r *http.Request, field string) string {
	for _, p := range []string{"__Host-releasetracker-", "releasetracker-"} {
		if c, e := r.Cookie(p + field); e == nil && c.Value != "" {
			return c.Value
		}
	}
	return ""
}
func validCSRF(r *http.Request) bool {
	v := sessionCookie(r, "csrf")
	header := r.Header.Get("X-CSRF-Token")
	refresh := sessionCookie(r, "refresh")
	nonce, sig, ok := strings.Cut(v, ".")
	if !ok || refresh == "" || len(nonce) == 0 || len(nonce) > 128 || len(sig) != 64 || strings.IndexFunc(v, func(r rune) bool { return r > 127 }) >= 0 || !hmac.Equal([]byte(header), []byte(v)) {
		return false
	}
	return hmac.Equal([]byte(sig), []byte(csrfSignature(refresh, nonce)))
}
func csrfSignature(refresh, nonce string) string {
	mac := hmac.New(sha256.New, []byte(refresh))
	mac.Write([]byte(nonce))
	return hex.EncodeToString(mac.Sum(nil))
}
