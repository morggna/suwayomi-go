package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

var ErrUnauthorized = errors.New("Unauthorized")
var encoding = base64.RawURLEncoding
var header = encoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))

type Auth struct {
	Mode, Username, PasswordHash string
	Secret                       []byte
	Now                          func() time.Time
}
type claims struct {
	Subject string `json:"sub"`
	Type    string `json:"typ"`
	Expires int64  `json:"exp"`
}

func (a Auth) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}
func (a Auth) sign(body string) []byte {
	mac := hmac.New(sha256.New, a.Secret)
	mac.Write([]byte(body))
	return mac.Sum(nil)
}

func (a Auth) issue(kind string, ttl time.Duration) string {
	b, _ := json.Marshal(claims{a.Username, kind, a.now().Add(ttl).Unix()})
	body := header + "." + encoding.EncodeToString(b)
	return body + "." + encoding.EncodeToString(a.sign(body))
}

func (a Auth) verify(token, kind string) bool {
	if len(token) > 4096 {
		return false
	}
	p := strings.Split(token, ".")
	if len(p) != 3 || p[0] != header {
		return false
	}
	signature, e := encoding.DecodeString(p[2])
	if e != nil || !hmac.Equal(signature, a.sign(p[0]+"."+p[1])) {
		return false
	}
	b, e := encoding.DecodeString(p[1])
	var c claims
	return e == nil && json.Unmarshal(b, &c) == nil && c.Subject == a.Username && c.Type == kind && c.Expires > a.now().Unix()
}

func (a Auth) Login(user, password string) (map[string]string, error) {
	if a.Mode != "NONE" {
		valid := bcrypt.CompareHashAndPassword([]byte(a.PasswordHash), []byte(password)) == nil
		if !valid || !hmac.Equal([]byte(user), []byte(a.Username)) {
			return nil, ErrUnauthorized
		}
	}
	return map[string]string{"accessToken": a.issue("access", 24*time.Hour), "refreshToken": a.issue("refresh", 30*24*time.Hour)}, nil
}

func (a Auth) Refresh(token string) (map[string]string, error) {
	if !a.verify(token, "refresh") {
		return nil, ErrUnauthorized
	}
	return map[string]string{"accessToken": a.issue("access", 24*time.Hour)}, nil
}

func (a Auth) Allowed(r *http.Request) bool {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	return a.Mode == "NONE" || (ok && strings.EqualFold(scheme, "Bearer") && a.verify(token, "access"))
}

func (a Auth) Protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.Allowed(r) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "Unauthorized", 401)
			return
		}
		next.ServeHTTP(w, r)
	})
}
