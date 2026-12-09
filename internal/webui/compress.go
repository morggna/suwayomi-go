package webui

import (
	"compress/gzip"
	"net/http"
	"strconv"
	"strings"
)

type compressedResponse struct {
	http.ResponseWriter
	writer *gzip.Writer
}

func (w compressedResponse) WriteHeader(status int) {
	if status != http.StatusNoContent && status != http.StatusNotModified {
		w.Header().Del("Content-Length")
		w.Header().Set("Content-Encoding", "gzip")
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w compressedResponse) Write(data []byte) (int, error) {
	if len(data) == 0 {
		return 0, nil
	}
	w.Header().Del("Content-Length")
	w.Header().Set("Content-Encoding", "gzip")
	return w.writer.Write(data)
}

func acceptsGzip(header string) bool {
	for _, item := range strings.Split(header, ",") {
		encoding, params, _ := strings.Cut(item, ";")
		if !strings.EqualFold(strings.TrimSpace(encoding), "gzip") {
			continue
		}
		k, v, found := strings.Cut(strings.TrimSpace(params), "=")
		if found && k == "q" {
			quality, err := strconv.ParseFloat(v, 64)
			return err == nil && quality > 0
		}
		return true
	}
	return false
}

func Compress(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/graphql" && !strings.HasPrefix(r.URL.Path, "/api/v1/web/") {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Add("Vary", "Accept-Encoding")
		if r.Method == http.MethodHead || !acceptsGzip(r.Header.Get("Accept-Encoding")) {
			next.ServeHTTP(w, r)
			return
		}
		writer := gzip.NewWriter(w)
		next.ServeHTTP(compressedResponse{w, writer}, r)
		if w.Header().Get("Content-Encoding") == "gzip" {
			_ = writer.Close()
		}
	})
}
