package identity

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	ErrSetupComplete    = errors.New("setup_complete")
	ErrSetupExpired     = errors.New("setup_expired")
	ErrSetupCode        = errors.New("invalid_setup_code")
	ErrSetupPassword    = errors.New("password_matches_setup_code")
	ErrPasswordTooShort = errors.New("Password must contain at least 8 characters")
)

func ValidateNewPassword(password string) error {
	if len(password) > 72 {
		return ErrPasswordTooLong
	}
	if utf8.RuneCountInString(password) < 8 {
		return ErrPasswordTooShort
	}
	return nil
}

// SetupCode belongs to one open runtime, never to the database or backup.
type SetupCode struct {
	digest  [sha256.Size]byte
	expires time.Time
	now     func() time.Time
}

func NewSetupCode(now func() time.Time) (*SetupCode, string) {
	var raw [10]byte
	rand.Read(raw[:])
	s := base32.NewEncoding("ABCDEFGHJKLMNPQRSTUVWXYZ23456789").EncodeToString(raw[:])
	code := "RT-" + s[:4] + "-" + s[4:8] + "-" + s[8:12] + "-" + s[12:]
	return &SetupCode{digest: sha256.Sum256(normalizeSetupCode(code)), expires: now().Add(30 * time.Minute), now: now}, code
}

func normalizeSetupCode(s string) []byte {
	return []byte(strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s), "-", "")))
}

func (s *SetupCode) Expired() bool { return !s.now().Before(s.expires) }

func (s *SetupCode) Validate(code, password string) error {
	if s == nil {
		return ErrSetupComplete
	}
	if s.Expired() {
		return ErrSetupExpired
	}
	provided := normalizeSetupCode(code)
	digest := sha256.Sum256(provided)
	if subtle.ConstantTimeCompare(digest[:], s.digest[:]) != 1 {
		return ErrSetupCode
	}
	if subtle.ConstantTimeCompare(provided, normalizeSetupCode(password)) == 1 {
		return ErrSetupPassword
	}
	return ValidateNewPassword(password)
}
