package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBrowserWriteOrigins(t *testing.T) {
	const publicOrigin = "https://manga.example.com"
	for _, tc := range []struct {
		name, origin string
		want         int
	}{
		{"public HTTPS via proxy", publicOrigin, http.StatusNoContent},
		{"direct LAN", "http://192.168.1.10:4567", http.StatusNoContent},
		{"third party", "https://evil.example", http.StatusForbidden},
		{"wrong scheme", "https://192.168.1.10:4567", http.StatusForbidden},
		{"origin with path", publicOrigin + "/path", http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := protectBrowserWrites(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}), false, publicOrigin)
			req := httptest.NewRequest(http.MethodPost, "http://192.168.1.10:4567/api/graphql", strings.NewReader(`{}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", tc.origin)
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != tc.want {
				t.Fatalf("status %d, want %d", res.Code, tc.want)
			}
		})
	}
}
