package media

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/bcrypt"
	"suwayomi-go/internal/auth"
	"suwayomi-go/internal/cbz"
	"suwayomi-go/internal/db"
	"suwayomi-go/internal/download"
	"suwayomi-go/internal/source"
)

func TestAuthAndMedia(t *testing.T) {
	dir := t.TempDir()
	d, e := db.Open(filepath.Join(dir, "db"))
	if e != nil {
		t.Fatal(e)
	}
	defer d.Close()
	ctx := context.Background()
	img := []byte{255, 216, 255, 224, 0, 16}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/big" {
			w.Write(make([]byte, cbz.Limit+1))
			return
		}
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/image", 302)
			return
		}
		w.Write(img)
	}))
	defer upstream.Close()
	mid, e := db.PutManga(ctx, d, db.Manga{SourceID: "0", Title: "Title", URL: "Title", Thumbnail: upstream.URL + "/redirect"}, false)
	if e != nil {
		t.Fatal(e)
	}
	big, e := db.PutManga(ctx, d, db.Manga{SourceID: "0", Title: "Big", URL: "Big", Thumbnail: upstream.URL + "/big"}, false)
	if e != nil {
		t.Fatal(e)
	}
	path := "Local source/Title/1.cbz"
	if e = cbz.Write(dir, path, 2, func(i int) ([]byte, string, error) {
		return append(append([]byte{}, img...), byte(i)), "image/jpeg", nil
	}); e != nil {
		t.Fatal(e)
	}
	if _, e = db.PutChapter(ctx, d, db.Chapter{MangaID: mid, URL: "Title/1.cbz", Name: "1", Order: 2, Downloaded: true, CBZ: path}, true); e != nil {
		t.Fatal(e)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("fixture"), bcrypt.MinCost)
	a := auth.Auth{Mode: "UI_LOGIN", Username: "reader", PasswordHash: string(hash), Secret: bytes.Repeat([]byte{1}, 32)}
	pair, _ := a.Login("reader", "fixture")
	r := source.NewRegistry()
	source.Builtins(r, dir)
	client, _ := source.NewHTTPClient("", source.HTTPClientOptions{AllowPrivateForTest: true})
	mux := http.NewServeMux()
	(Server{DB: d, Auth: a, Sources: r, Downloads: &download.Manager{Dir: dir}, Client: client, Cache: filepath.Join(dir, "cache")}).Register(mux)
	h := WithoutRedirects(mux)
	request := func(path, token string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("GET", path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want || w.Header().Get("Location") != "" {
			t.Fatalf("%s: status %d expected %d", path, w.Code, want)
		}
		return w
	}
	cover := fmt.Sprintf("/api/v1/manga/%d/thumbnail", mid)
	page := fmt.Sprintf("/api/v1/manga/%d/chapter/2/page/1", mid)
	request("/health", "", 200)
	request("/api/v1/settings/about", pair["accessToken"], 200)
	request(cover, "", 401)
	request(page, pair["refreshToken"], 401)
	request("/api/v1//settings/about", pair["accessToken"], 404)
	request("/api/v1/extension/icon/eu.kanade.tachiyomi.extension.zh.copymanga", pair["accessToken"], 200)
	request(cover, pair["accessToken"], 200)
	request(fmt.Sprintf("/api/v1/manga/%d/thumbnail", big), pair["accessToken"], 502)
	w := request(page, pair["accessToken"], 200)
	if w.Header().Get("Content-Type") != "image/jpeg" || !bytes.Equal(w.Body.Bytes(), append(img, 1)) {
		t.Fatal("wrong CBZ page bytes")
	}
	request(page+"0", pair["accessToken"], 404)
}
