package sqlite

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/gin-gonic/gin"
)

func TestAccountProfile(t *testing.T) {
	q, _ := newTestQueue(t)
	token := fixtureApprover(t, q)
	access := identity.Access{Reader: sessionQueries{q.db}, KeyFunc: q.JWTKey}
	r := gin.New()
	controller.RegisterLogin(r, q, access)
	r.GET("/api/auth/me", controller.ReadAccess(access, false), controller.Me)
	request := func(body fields, auth string, status int) fields {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		method := "PATCH"
		if body == nil {
			method = "GET"
		}
		req := httptest.NewRequest(method, "/api/auth/me", bytes.NewReader(raw))
		switch auth {
		case "cookie":
			req.AddCookie(&http.Cookie{Name: "releasetracker-access", Value: token})
		case "bearer":
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s: got %d, want %d", method, rec.Code, status)
		}
		var result fields
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	patch := func(in fields, status int) fields { t.Helper(); return request(in, "bearer", status) }
	picture := func(size int) string {
		img := image.NewNRGBA(image.Rect(0, 0, size, size))
		img.Set(0, 0, color.NRGBA{R: 255, A: 128})
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		buf.WriteString("private-metadata")
		return base64.StdEncoding.EncodeToString(buf.Bytes())
	}
	photo := picture(128)
	request(fields{"email": "other@example.com"}, "", 401)
	request(fields{"email": "other@example.com"}, "cookie", 403)
	patch(fields{"username": "renamed", "email": "other@example.com"}, 422)
	patch(fields{}, 422)
	patch(fields{"avatar_png": strings.Repeat("x", 100<<10)}, 413)
	for _, v := range []string{"https://example.test/avatar", "bad!", base64.StdEncoding.EncodeToString([]byte("<svg/>")), picture(129)} {
		patch(fields{"email": "other@example.com", "avatar_png": v}, 422)
	}
	for _, v := range []string{"invalid", "User <user@example.test>", strings.Repeat("a", 255) + "@example.test"} {
		patch(fields{"email": v, "avatar_png": photo}, 422)
	}
	me := request(nil, "bearer", 200)
	if me["email"] != "admin@example.invalid" || me["avatar_url"] != nil {
		t.Fatal("invalid updates changed the profile")
	}
	saved := patch(fields{"email": " user+one@example.test ", "avatar_png": photo}, 200)
	avatar, ok := saved["avatar_url"].(string)
	if !ok || !strings.HasPrefix(avatar, "data:image/png;base64,") || saved["email"] != "user+one@example.test" {
		t.Fatal("invalid profile")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(avatar, "data:image/png;base64,"))
	if err != nil || bytes.Contains(raw, []byte("private-metadata")) {
		t.Fatal("avatar was not normalized")
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil || img.Bounds().Dx() != 128 || img.Bounds().Dy() != 128 || color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA).A != 128 {
		t.Fatal("avatar pixels changed")
	}
	execQueue(t, q, `INSERT INTO users(username,email,password_hash,created_at) VALUES('other','used@example.test','','2026-01-01')`)
	patch(fields{"email": "used@example.test", "avatar_png": ""}, 409)
	me = request(nil, "bearer", 200)
	if me["username"] != "fixture-admin" || me["avatar_url"] != avatar || me["email"] != saved["email"] {
		t.Fatal("unexpected profile after conflict")
	}
	if patch(fields{"email": ""}, 200)["avatar_url"] != avatar {
		t.Fatal("email change discarded avatar")
	}
	patch(fields{"avatar_png": ""}, 200)
	me = request(nil, "bearer", 200)
	if me["avatar_url"] != nil || me["email"] != "" {
		t.Fatal("profile was not cleared")
	}
	execQueue(t, q, `UPDATE settings SET value='999' WHERE key='system.admin_user_id'`)
	patch(fields{"avatar_png": photo}, 403)
}
