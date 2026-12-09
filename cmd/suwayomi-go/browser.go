package main

import (
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
)

func protectBrowserWrites(next http.Handler, localOnly bool, publicOrigin string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if localOnly {
			host := r.Host
			if name, _, err := net.SplitHostPort(host); err == nil {
				host = name
			}
			if ip := net.ParseIP(strings.Trim(host, "[]")); !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback()) {
				http.Error(w, "Anonymous access requires a loopback host", http.StatusForbidden)
				return
			}
		}
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/") {
			if origin := r.Header.Get("Origin"); origin != "" {
				scheme := "http"
				if r.TLS != nil {
					scheme = "https"
				}
				expected := scheme + "://" + r.Host
				if publicOrigin != "" && !localOnly {
					expected = publicOrigin
				}
				u, err := url.Parse(origin)
				if err != nil || !strings.EqualFold(origin, expected) || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
					http.Error(w, "Cross-origin request denied", http.StatusForbidden)
					return
				}
			}
			if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
				http.Error(w, "Cross-site request denied", http.StatusForbidden)
				return
			}
			if kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || kind != "application/json" {
				http.Error(w, "Expected application/json", http.StatusUnsupportedMediaType)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
