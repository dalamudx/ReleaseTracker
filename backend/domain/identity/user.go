// Package identity contains the public 1.1.19 user fields, never credentials or session hashes.
package identity

import "time"

type User struct {
	ID        int64   `json:"id"`
	Username  string  `json:"username"`
	Email     string  `json:"email"`
	Provider  *string `json:"oauth_provider"`
	Subject   *string `json:"oauth_sub"`
	Avatar    *string `json:"avatar_url"`
	Status    string  `json:"status"`
	Created   string  `json:"created_at"`
	LastLogin *string `json:"last_login_at"`
}

type Session struct {
	User    User
	Expires time.Time
	Admin   bool
}
