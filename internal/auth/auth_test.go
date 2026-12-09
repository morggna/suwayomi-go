package auth

import (
	"bytes"
	"golang.org/x/crypto/bcrypt"
	"net/http/httptest"
	"testing"
	"time"
)

func TestTokenTypesAndExpiry(t *testing.T) {
	hash, e := bcrypt.GenerateFromPassword([]byte("fixture"), bcrypt.MinCost)
	if e != nil {
		t.Fatal(e)
	}
	now := time.Unix(1000, 0)
	auth := Auth{Mode: "UI_LOGIN", Username: "reader", PasswordHash: string(hash), Secret: bytes.Repeat([]byte{2}, 32), Now: func() time.Time { return now }}
	if _, e = auth.Login("reader", "wrong"); e != ErrUnauthorized {
		t.Fatal("bad password accepted")
	}
	pair, e := auth.Login("reader", "fixture")
	if e != nil {
		t.Fatal(e)
	}
	check := func(token string) bool {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		return auth.Allowed(r)
	}
	if !check(pair["accessToken"]) || check(pair["refreshToken"]) || check(pair["accessToken"]+"A") {
		t.Fatal("unexpected verification result")
	}
	if _, e = auth.Refresh(pair["accessToken"]); e != ErrUnauthorized {
		t.Fatal("access token used as refresh")
	}
	now = now.Add(24 * time.Hour)
	if check(pair["accessToken"]) {
		t.Fatal("expired access token accepted")
	}
	updated, e := auth.Refresh(pair["refreshToken"])
	if e != nil || !check(updated["accessToken"]) {
		t.Fatal("refresh failed")
	}
	now = now.Add(30 * 24 * time.Hour)
	if _, e = auth.Refresh(pair["refreshToken"]); e != ErrUnauthorized {
		t.Fatal("expired refresh token accepted")
	}
}
