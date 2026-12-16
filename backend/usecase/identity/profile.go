package identity

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/draw"
	"image/png"
	"net/mail"
	"strings"
)

var ErrEmailTaken = errors.New("email_taken")

type Profile struct {
	Email  string  `json:"email"`
	Avatar *string `json:"avatar_url"`
}

// Omitted fields stay unchanged. An empty value clears the field.
type ProfileChange struct {
	Email, Avatar *string
}

func NewProfileChange(email, avatar *string) (ProfileChange, error) {
	var change ProfileChange
	if email == nil && avatar == nil {
		return change, errors.New("empty_profile")
	}
	if email != nil {
		value := strings.TrimSpace(*email)
		if value != "" {
			addr, err := mail.ParseAddress(value)
			if len(value) > 254 || err != nil || addr.Address != value {
				return change, errors.New("invalid_email")
			}
		}
		change.Email = &value
	}
	if avatar != nil && *avatar != "" {
		value, err := avatarURL(*avatar)
		if err != nil {
			return change, err
		}
		avatar = &value
	}
	change.Avatar = avatar
	return change, nil
}

// The browser sends only the cropped pixels, never the original photo or a remote URL.
func avatarURL(encoded string) (string, error) {
	invalid := errors.New("invalid_avatar")
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", invalid
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width != 128 || cfg.Height != 128 {
		return "", invalid
	}
	src, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", invalid
	}
	// Normalize to 8-bit channels and discard metadata and trailing data.
	pixels := image.NewNRGBA(src.Bounds())
	draw.Draw(pixels, pixels.Bounds(), src, image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, pixels); err != nil || buf.Len() > 68<<10 {
		return "", invalid
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}
