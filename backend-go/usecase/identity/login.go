package identity

import (
	"errors"

	domain "github.com/dalamudx/ReleaseTracker/backend-go/domain/identity"
)

var (
	ErrCredentials     = errors.New("Invalid credentials")
	ErrInactive        = errors.New("User account is not active")
	ErrOldPassword     = errors.New("Invalid old password")
	ErrPasswordTooLong = errors.New("Password exceeds bcrypt length limit")
)

type LoginResult struct {
	User  domain.User `json:"user"`
	Token TokenPair   `json:"token"`
}
