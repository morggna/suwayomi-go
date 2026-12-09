package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"

	"golang.org/x/crypto/bcrypt"
	"suwayomi-go/internal/auth"
	"suwayomi-go/internal/cbz"
	"suwayomi-go/internal/db"
	"suwayomi-go/internal/download"
	"suwayomi-go/internal/source"
	"suwayomi-go/internal/upscale"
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
	var raw bytes.Buffer
	if e = png.Encode(&raw, image.NewGray(image.Rect(0, 0, 1, 1))); e != nil {
		t.Fatal(e)
	}
	path := "Local source/Title/1.cbz"
	if e = cbz.Write(dir, path, 2, func(i int) ([]byte, string, error) {
		if i == 0 {
			return raw.Bytes(), "image/png", nil
		}
		return append(append([]byte{}, img...), byte(i)), "image/jpeg", nil
	}); e != nil {
		t.Fatal(e)
	}
	chapter, e := db.PutChapter(ctx, d, db.Chapter{MangaID: mid, URL: "Title/1.cbz", Name: "1", Order: 2, Downloaded: true, CBZ: path}, true)
	if e != nil {
		t.Fatal(e)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("fixture"), bcrypt.MinCost)
	a := auth.Auth{Mode: "UI_LOGIN", Username: "reader", PasswordHash: string(hash), Secret: bytes.Repeat([]byte{1}, 32)}
	pair, _ := a.Login("reader", "fixture")
	r := source.NewRegistry()
	source.Builtins(r, dir)
	client, _ := source.NewHTTPClient("", source.HTTPClientOptions{AllowPrivateForTest: true})
	cache := filepath.Join(dir, "cache")
	settings := upscale.Defaults()
	hashKey := sha256.New()
	fmt.Fprintf(hashKey, "resident-animevideov3-v2/%s/%s/%d/%d/%d/", settings.Binary, settings.ModelDir, settings.Scale, settings.Noise, settings.Quality)
	hashKey.Write(raw.Bytes())
	webp, e := base64.StdEncoding.DecodeString("UklGRhwAAABXRUJQVlA4TA8AAAAvAUAAAAcQ/Y/+ByKi/wEA")
	if e != nil {
		t.Fatal(e)
	}
	if e = StoreImage(filepath.Join(cache, "pages-upscaled", strconv.Itoa(chapter), fmt.Sprintf("0-%x.webp", hashKey.Sum(nil)[:10])), webp); e != nil {
		t.Fatal(e)
	}
	mux := http.NewServeMux()
	(Server{DB: d, Auth: a, Sources: r, Downloads: &download.Manager{Dir: dir}, Client: client, Cache: cache, Upscale: upscale.New(settings, cache)}).Register(mux)
	h := WithoutRedirects(mux)
	request := func(path, token string, want int, etag ...string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("GET", path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if len(etag) > 0 {
			req.Header.Set("If-None-Match", etag[0])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want || w.Header().Get("Location") != "" {
			t.Fatalf("%s: status %d expected %d", path, w.Code, want)
		}
		return w
	}
	cover := fmt.Sprintf("/api/v1/manga/%d/thumbnail", mid)
	enhanced := fmt.Sprintf("/api/v1/manga/%d/chapter/2/page/0", mid)
	page := fmt.Sprintf("/api/v1/manga/%d/chapter/2/page/1", mid)
	checkCache := func(w *httptest.ResponseRecorder, control, pragma string) {
		t.Helper()
		for key, value := range map[string]string{"Cache-Control": control, "CDN-Cache-Control": "no-store", "Vary": "Authorization", "Pragma": pragma} {
			if got := w.Header().Get(key); got != value {
				t.Errorf("%s = %q, want %q", key, got, value)
			}
		}
	}
	const noStore = "private, no-store, no-cache, must-revalidate"
	token := pair["accessToken"]
	request("/health", "", 200)
	request("/api/v1/settings/about", token, 200)
	checkCache(request(cover, "", 401), noStore, "no-cache")
	checkCache(request(page, pair["refreshToken"], 401), noStore, "no-cache")
	request("/api/v1//settings/about", token, 404)
	request("/api/v1/extension/icon/eu.kanade.tachiyomi.extension.zh.copymanga", token, 200)
	for _, fixture := range []struct{ path, control, upscale string }{
		{cover, "private, max-age=604800", ""},
		{page + "/raw", "private, max-age=86400", "0"},
		{enhanced, "private, max-age=86400", "1"},
	} {
		w := request(fixture.path, token, 200)
		checkCache(w, fixture.control, "")
		etag := w.Header().Get("ETag")
		if etag == "" || w.Header().Get("X-Suwayomi-Upscaled") != fixture.upscale {
			t.Fatalf("unexpected validators or upscale status for %s", fixture.path)
		}
		notModified := request(fixture.path, token, 304, etag)
		checkCache(notModified, fixture.control, "")
		if notModified.Header().Get("ETag") != etag || notModified.Body.Len() != 0 {
			t.Fatalf("invalid conditional response for %s", fixture.path)
		}
	}
	checkCache(request(fmt.Sprintf("/api/v1/manga/%d/thumbnail", big), token, 502), noStore, "no-cache")
	w := request(page, token, 200)
	checkCache(w, noStore, "no-cache")
	if got := w.Header().Get("X-Suwayomi-Upscaled"); got != "skipped" {
		t.Fatalf("upscale status %q, want skipped", got)
	}
	if w.Header().Get("Content-Type") != "image/jpeg" || !bytes.Equal(w.Body.Bytes(), append(img, 1)) {
		t.Fatal("wrong CBZ page bytes")
	}
	checkCache(request(page+"0", token, 404), noStore, "no-cache")
}
