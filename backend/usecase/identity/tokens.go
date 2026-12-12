package identity

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

var ErrRefresh = errors.New("Invalid refresh token")
var ErrTokenType = errors.New("Invalid token type")

type claims struct {
	jwt.RegisteredClaims
	Type string `json:"type"`
}

type TokenPair struct {
	Access    string `json:"access_token"`
	Refresh   string `json:"refresh_token"`
	Type      string `json:"token_type"`
	ExpiresIn int    `json:"expires_in"`
}

func TokenHash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

func verifiedClaims(key []byte, token string) (claims, error) {
	var c claims
	if len(key) == 0 {
		return c, ErrUnavailable
	}
	_, err := jwt.ParseWithClaims(token, &c, func(t *jwt.Token) (any, error) {
		if _, ok := t.Header["crit"]; ok {
			return nil, ErrInvalid
		}
		return key, nil
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired(), jwt.WithIssuedAt())
	return c, err
}

func RefreshSubject(key []byte, token string) (string, error) {
	c, err := verifiedClaims(key, token)
	if err != nil {
		return "", ErrRefresh
	}
	if c.Type != "refresh" || c.Subject == "" {
		return "", ErrTokenType
	}
	return c.Subject, nil
}

func NewPair(key []byte, subject string, now time.Time) (TokenPair, error) {
	if len(key) == 0 || subject == "" {
		return TokenPair{}, ErrUnavailable
	}
	sign := func(kind string, ttl time.Duration) (string, error) {
		id, err := uuid.NewRandom()
		if err != nil {
			return "", err
		}
		c := claims{RegisteredClaims: jwt.RegisteredClaims{Subject: subject, ID: strings.ReplaceAll(id.String(), "-", ""), ExpiresAt: jwt.NewNumericDate(now.Add(ttl))}, Type: kind}
		return jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(key)
	}
	a, err := sign("access", 30*time.Minute)
	if err != nil {
		return TokenPair{}, err
	}
	r, err := sign("refresh", 7*24*time.Hour)
	if err != nil {
		return TokenPair{}, err
	}
	return TokenPair{Access: a, Refresh: r, Type: "Bearer", ExpiresIn: 1800}, nil
}
