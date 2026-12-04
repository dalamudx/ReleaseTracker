package controller_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	d "github.com/dalamudx/ReleaseTracker/backend-go/domain/identity"
	u "github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
)

type reader struct {
	hash    string
	session d.Session
}

func (*reader) PasswordResetRequired(context.Context) (bool, error) { return false, nil }
func (r *reader) Session(_ context.Context, hash string) (*d.Session, error) {
	if hash != r.hash {
		return nil, nil
	}
	return &r.session, nil
}

func TestAdminReadAccess(t *testing.T) {
	key := []byte(strings.Repeat("x", 32))
	r := &reader{session: d.Session{User: d.User{ID: 2, Username: "admin", Status: "active"}, Expires: time.Now().Add(time.Hour)}}
	access := u.Access{Reader: r, Key: key}
	router := gin.New()
	router.GET("/", controller.ReadAccess(access, true), controller.Me)
	send := func(token string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want || strings.Contains(w.Body.String(), token) || (want == 401) != (w.Header().Get("WWW-Authenticate") == "Bearer") {
			t.Fatalf("want status %d, got %d", want, w.Code)
		}
	}
	sign := func(sub, typ string, exp time.Time, method jwt.SigningMethod, signKey []byte) string {
		t.Helper()
		tok, err := jwt.NewWithClaims(method, jwt.MapClaims{"sub": sub, "type": typ, "exp": exp.Unix()}).SignedString(signKey)
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256([]byte(tok))
		r.hash = hex.EncodeToString(digest[:])
		return tok
	}
	future := time.Now().Add(time.Hour)
	tok := sign("2", "access", future, jwt.SigningMethodHS256, key)
	send(tok, 403)
	r.session.Admin = true
	send(tok, 200)
	router.POST("/preview", controller.PreviewAccess(access), controller.VersionPreview)
	testPreviewAuth(t, router, tok)
	r.hash = ""
	send(tok, 401)
	send(sign("2", "refresh", future, jwt.SigningMethodHS256, key), 401)
	send(sign("1", "access", future, jwt.SigningMethodHS256, key), 401)
	send(sign("2", "access", time.Now().Add(-time.Hour), jwt.SigningMethodHS256, key), 401)
	send(sign("2", "access", future, jwt.SigningMethodHS384, key), 401)
	send(sign("2", "access", future, jwt.SigningMethodHS256, []byte(strings.Repeat("y", 32))), 401)
}
