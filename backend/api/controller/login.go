package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/gin-gonic/gin"
)

type loginStore interface {
	Login(context.Context, string, string, *string, *string) (identity.LoginResult, error)
}

type localAuthStore interface {
	loginStore
	ChangePassword(context.Context, string, string, string) error
	UpdateProfile(context.Context, int64, identity.ProfileChange) (identity.Profile, error)
}

func requestLoginAudit(c *gin.Context) (*string, *string) {
	var agent, peer *string
	if c.Request.Header.Values("User-Agent") != nil {
		a := c.Request.UserAgent()
		agent = &a
	}
	if p := effectivePeer(c); p != "" && p != "unknown" {
		peer = &p
	}
	return agent, peer
}

func localLogin(c *gin.Context, s loginStore) (identity.LoginResult, bool) {
	var in struct {
		User     *string `json:"username"`
		Password *string `json:"password"`
	}
	d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 8192))
	err := d.Decode(&in)
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		c.JSON(413, gin.H{"detail": "Request body too large"})
		return identity.LoginResult{}, false
	}
	if err != nil || d.Decode(new(any)) != io.EOF || in.User == nil || in.Password == nil {
		c.JSON(422, gin.H{"detail": "Invalid login request"})
		return identity.LoginResult{}, false
	}
	agent, peer := requestLoginAudit(c)
	if s != nil {
		result, err := s.Login(c.Request.Context(), *in.User, *in.Password, agent, peer)
		switch {
		case err == nil:
			return result, true
		case errors.Is(err, identity.ErrCredentials), errors.Is(err, identity.ErrReset), errors.Is(err, identity.ErrInactive):
			c.JSON(401, gin.H{"detail": err.Error()})
			return identity.LoginResult{}, false
		}
	}
	c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
	return identity.LoginResult{}, false
}

func RegisterLogin(r gin.IRoutes, store localAuthStore, access identity.Access) {
	r.POST("/api/auth/login", func(c *gin.Context) {
		if result, ok := localLogin(c, store); ok {
			c.Header("Cache-Control", "no-store")
			c.JSON(200, result)
		}
	})
	r.POST("/api/auth/token", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8192)
		if err := c.Request.ParseForm(); err != nil {
			var large *http.MaxBytesError
			if errors.As(err, &large) {
				c.JSON(413, gin.H{"detail": "Request body too large"})
				return
			}
			c.JSON(422, gin.H{"detail": "Invalid login request"})
			return
		}
		if !c.Request.PostForm.Has("username") || !c.Request.PostForm.Has("password") {
			c.JSON(422, gin.H{"detail": "Invalid login request"})
			return
		}
		agent, peer := requestLoginAudit(c)
		if store != nil {
			result, err := store.Login(c.Request.Context(), c.Request.PostForm.Get("username"), c.Request.PostForm.Get("password"), agent, peer)
			switch {
			case err == nil:
				c.Header("Cache-Control", "no-store")
				c.JSON(200, result.Token)
				return
			case errors.Is(err, identity.ErrCredentials), errors.Is(err, identity.ErrReset), errors.Is(err, identity.ErrInactive):
				c.Header("WWW-Authenticate", "Bearer")
				c.JSON(401, gin.H{"detail": "Incorrect username or password"})
				return
			}
		}
		c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
	})
	r.POST("/api/auth/register", func(c *gin.Context) {
		token, ok := sessionToken(c, true)
		if !ok {
			return
		}
		if _, err := access.Read(c.Request.Context(), token, true); err != nil {
			code := http.StatusUnauthorized
			switch err {
			case identity.ErrForbidden:
				code = http.StatusForbidden
			case identity.ErrUnavailable:
				code = http.StatusServiceUnavailable
			default:
				c.Header("WWW-Authenticate", "Bearer")
			}
			c.JSON(code, gin.H{"detail": err.Error()})
			return
		}
		var in struct {
			User     *string `json:"username"`
			Email    *string `json:"email"`
			Password *string `json:"password"`
		}
		d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 8192))
		err := d.Decode(&in)
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			c.JSON(413, gin.H{"detail": "Request body too large"})
			return
		}
		if err != nil || d.Decode(new(any)) != io.EOF || in.User == nil || in.Email == nil || in.Password == nil {
			c.JSON(422, gin.H{"detail": "Invalid register request"})
			return
		}
		c.JSON(403, gin.H{"detail": "Registration is disabled in single-admin mode"})
	})
	r.PATCH("/api/auth/me", func(c *gin.Context) {
		user, ok := requireAdminForOIDC(c, access, true)
		if !ok {
			return
		}
		var in struct {
			Email  *string `json:"email"`
			Avatar *string `json:"avatar_png"`
		}
		if !decodeStrictJSONLimit(c, &in, 96<<10) {
			return
		}
		change, err := identity.NewProfileChange(in.Email, in.Avatar)
		if err != nil {
			c.JSON(422, gin.H{"code": err.Error()})
			return
		}
		profile, err := store.UpdateProfile(c.Request.Context(), user.ID, change)
		switch {
		case errors.Is(err, identity.ErrEmailTaken):
			c.JSON(409, gin.H{"code": err.Error()})
		case err != nil:
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
		default:
			c.Header("Cache-Control", "no-store")
			c.JSON(200, profile)
		}
	})
	r.POST("/api/auth/change-password", func(c *gin.Context) {
		token, ok := sessionToken(c, true)
		if !ok {
			return
		}
		var in struct {
			Old *string `json:"old_password"`
			New *string `json:"new_password"`
		}
		d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 8192))
		err := d.Decode(&in)
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			c.JSON(413, gin.H{"detail": "Request body too large"})
			return
		}
		if err != nil || d.Decode(new(any)) != io.EOF || in.Old == nil || in.New == nil {
			c.JSON(422, gin.H{"detail": "Invalid password change request"})
			return
		}
		if store != nil {
			err := store.ChangePassword(c.Request.Context(), token, *in.Old, *in.New)
			switch {
			case err == nil:
				c.JSON(200, gin.H{"message": "Password changed successfully"})
				return
			case errors.Is(err, identity.ErrPasswordTooShort), errors.Is(err, identity.ErrOldPassword), errors.Is(err, identity.ErrPasswordTooLong), errors.Is(err, identity.ErrInvalid), errors.Is(err, identity.ErrRevoked), errors.Is(err, identity.ErrExpired), errors.Is(err, identity.ErrReset):
				c.JSON(400, gin.H{"detail": err.Error()})
				return
			}
		}
		c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
	})
}
