package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/credentials"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/gin-gonic/gin"
)

type credentialsStore interface {
	RepositoryDirectory(context.Context) (credentials.RepositoryDirectory, error)
	CountCredentials(context.Context) (int, error)
	ListCredentialsPaginated(context.Context, int, int) ([]credentials.Credential, error)
	GetCredential(context.Context, int64) (*credentials.Credential, error)
	GetCredentialReferences(context.Context, credentials.Credential) (credentials.References, error)
	GetDeploymentEnvironmentCountsByCredentialIDs(context.Context, []int64) (map[int64]int, error)
	CreateCredential(context.Context, credentials.Credential) (int64, error)
	UpdateCredential(context.Context, int64, credentials.UpdatePatch) (string, error)
	DeleteCredential(context.Context, int64) (string, error)
}

func RegisterCredentials(r gin.IRoutes, store credentialsStore, access identity.Access) {
	r.GET("/api/credentials/repositories", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		directory, err := store.RepositoryDirectory(c.Request.Context())
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(200, directory)
	})
	r.GET("/api/credentials", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		skip, limit := 0, 20
		if s := c.Query("skip"); s != "" {
			v, err := strconv.Atoi(s)
			if err != nil || v < 0 {
				c.JSON(422, gin.H{"detail": "Invalid skip"})
				return
			}
			skip = v
		}
		if l := c.Query("limit"); l != "" {
			v, err := strconv.Atoi(l)
			if err != nil || v < 0 {
				c.JSON(422, gin.H{"detail": "Invalid limit"})
				return
			}
			limit = v
		}
		total, err := store.CountCredentials(c.Request.Context())
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		list, err := store.ListCredentialsPaginated(c.Request.Context(), skip, limit)
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		ids := make([]int64, 0, len(list))
		for _, item := range list {
			ids = append(ids, item.ID)
		}
		rcCounts, err := store.GetDeploymentEnvironmentCountsByCredentialIDs(c.Request.Context(), ids)
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		items := make([]map[string]any, 0, len(list))
		for _, item := range list {
			refs, err := store.GetCredentialReferences(c.Request.Context(), item)
			if err != nil {
				c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
				return
			}
			items = append(items, credentials.Serialize(item, rcCounts[item.ID], refs.Counts()))
		}
		c.JSON(200, gin.H{"items": items, "total": total, "skip": skip, "limit": limit})
	})

	r.GET("/api/credentials/:credential_id", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("credential_id"), 10, 64)
		if err != nil {
			c.JSON(422, gin.H{"detail": "Invalid credential_id"})
			return
		}
		cred, err := store.GetCredential(c.Request.Context(), id)
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		if cred == nil {
			c.JSON(404, gin.H{"detail": "Credential not found"})
			return
		}
		rcCounts, err := store.GetDeploymentEnvironmentCountsByCredentialIDs(c.Request.Context(), []int64{id})
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		refs, err := store.GetCredentialReferences(c.Request.Context(), *cred)
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(200, credentials.Serialize(*cred, rcCounts[id], refs.Counts()))
	})

	r.GET("/api/credentials/:credential_id/references", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("credential_id"), 10, 64)
		if err != nil {
			c.JSON(422, gin.H{"detail": "Invalid credential_id"})
			return
		}
		cred, err := store.GetCredential(c.Request.Context(), id)
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		if cred == nil {
			c.JSON(404, gin.H{"detail": "Credential not found"})
			return
		}
		refs, err := store.GetCredentialReferences(c.Request.Context(), *cred)
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(200, gin.H{
			"credential_id": id,
			"references":    refs,
			"counts":        refs.Counts(),
			"deletable":     !refs.HasAny(),
		})
	})

	r.POST("/api/credentials", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		var in struct {
			Name        *string        `json:"name"`
			Type        *string        `json:"type"`
			Token       string         `json:"token"`
			Secrets     map[string]any `json:"secrets"`
			Description *string        `json:"description"`
		}
		d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 131072))
		err := d.Decode(&in)
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			c.JSON(413, gin.H{"detail": "Request body too large"})
			return
		}
		if err != nil || d.Decode(new(any)) != io.EOF || in.Name == nil || in.Type == nil || !credentials.IsValidType(*in.Type) {
			c.JSON(422, gin.H{"detail": "Invalid credential request"})
			return
		}
		if in.Secrets == nil {
			in.Secrets = map[string]any{}
		}
		id, err := store.CreateCredential(c.Request.Context(), credentials.Credential{
			Name:        *in.Name,
			Type:        *in.Type,
			Token:       in.Token,
			Secrets:     in.Secrets,
			Description: in.Description,
		})
		if err != nil {
			switch {
			case errors.Is(err, credentials.ErrNameExists):
				c.JSON(400, gin.H{"detail": err.Error()})
			case errors.Is(err, credentials.ErrInvalidInput):
				c.JSON(400, gin.H{"detail": "Create failed: " + err.Error()})
			default:
				c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			}
			return
		}
		c.JSON(200, gin.H{"message": "Credential " + *in.Name + " created", "id": id})
	})

	r.PUT("/api/credentials/:credential_id", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("credential_id"), 10, 64)
		if err != nil {
			c.JSON(422, gin.H{"detail": "Invalid credential_id"})
			return
		}
		var raw map[string]json.RawMessage
		d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 131072))
		err = d.Decode(&raw)
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			c.JSON(413, gin.H{"detail": "Request body too large"})
			return
		}
		if err != nil || d.Decode(new(any)) != io.EOF || raw == nil {
			c.JSON(422, gin.H{"detail": "Invalid credential update request"})
			return
		}
		var patch credentials.UpdatePatch
		if v, ok := raw["type"]; ok && string(v) != "null" {
			var s string
			if json.Unmarshal(v, &s) != nil || !credentials.IsValidType(s) {
				c.JSON(422, gin.H{"detail": "Invalid credential type"})
				return
			}
			patch.Type = &s
		}
		if v, ok := raw["token"]; ok {
			patch.HasToken = true
			if string(v) != "null" {
				var s string
				if json.Unmarshal(v, &s) != nil {
					c.JSON(422, gin.H{"detail": "Invalid token"})
					return
				}
				patch.Token = &s
			}
		}
		if v, ok := raw["secrets"]; ok {
			patch.HasSecrets = true
			if string(v) != "null" {
				var m map[string]any
				if json.Unmarshal(v, &m) != nil {
					c.JSON(422, gin.H{"detail": "Invalid secrets"})
					return
				}
				patch.Secrets = m
			}
		}
		if v, ok := raw["description"]; ok {
			patch.HasDescription = true
			if string(v) != "null" {
				var s string
				if json.Unmarshal(v, &s) != nil {
					c.JSON(422, gin.H{"detail": "Invalid description"})
					return
				}
				patch.Description = &s
			}
		}
		name, err := store.UpdateCredential(c.Request.Context(), id, patch)
		if err != nil {
			switch {
			case errors.Is(err, credentials.ErrNotFound):
				c.JSON(404, gin.H{"detail": err.Error()})
			case errors.Is(err, credentials.ErrInvalidInput):
				c.JSON(400, gin.H{"detail": "Update failed: " + err.Error()})
			default:
				c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			}
			return
		}
		c.JSON(200, gin.H{"message": "Credential " + name + " updated"})
	})

	r.DELETE("/api/credentials/:credential_id", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		id, err := strconv.ParseInt(c.Param("credential_id"), 10, 64)
		if err != nil {
			c.JSON(422, gin.H{"detail": "Invalid credential_id"})
			return
		}
		name, err := store.DeleteCredential(c.Request.Context(), id)
		if err != nil {
			var inUse *credentials.InUseError
			switch {
			case errors.Is(err, credentials.ErrNotFound):
				c.JSON(404, gin.H{"detail": err.Error()})
			case errors.As(err, &inUse):
				c.JSON(409, gin.H{"detail": gin.H{
					"message":    "Credential is in use and cannot be deleted",
					"references": inUse.References,
					"counts":     inUse.Counts,
				}})
			default:
				c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			}
			return
		}
		c.JSON(200, gin.H{"message": "Credential " + name + " deleted"})
	})
}
