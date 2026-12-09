package media

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"

	"suwayomi-go/assets"
	"suwayomi-go/internal/auth"
	"suwayomi-go/internal/cbz"
	"suwayomi-go/internal/db"
	"suwayomi-go/internal/download"
	"suwayomi-go/internal/source"
	"suwayomi-go/internal/upscale"
)

type Server struct {
	flights   *singleflight.Group
	Upscale   *upscale.Engine
	DB        *db.DB
	Auth      auth.Auth
	Sources   *source.Registry
	Downloads *download.Manager
	Client    *source.HTTPClient
	Cache     string
}

func (s Server) Register(mux *http.ServeMux) {
	if s.flights == nil {
		s.flights = &singleflight.Group{}
	}
	api := http.NewServeMux()
	protected := s.Auth.Protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// ServeMux otherwise redirects paths containing duplicate slashes or dot segments.
		if clean := path.Clean(r.URL.Path); clean != r.URL.Path {
			http.NotFound(w, r)
			return
		}
		api.ServeHTTP(w, r)
	}))
	mux.HandleFunc("/api/v1/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/manga/") {
			setMangaCacheDefaults(w.Header())
		}
		protected.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"ok"}`)
	})
	api.HandleFunc("GET /api/v1/settings/about", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"name": "suwayomi-go", "version": "0.1.0"})
	})
	for pattern, handler := range map[string]http.HandlerFunc{
		"GET /api/v1/extension/icon/{pkgName}":                                    s.icon,
		"GET /api/v1/manga/{id}/thumbnail":                                        s.thumbnail,
		"GET /api/v1/manga/{mangaId}/chapter/{chapterIndex}/page/{pageIndex}":     s.page,
		"GET /api/v1/manga/{mangaId}/chapter/{chapterIndex}/page/{pageIndex}/raw": s.rawPage,
	} {
		api.Handle(pattern, handler)
	}
}

func setMangaCacheDefaults(h http.Header) {
	h.Set("Cache-Control", "private, no-store, no-cache, must-revalidate")
	h.Set("CDN-Cache-Control", "no-store")
	h.Set("Pragma", "no-cache")
	h.Add("Vary", "Authorization")
}

func reply(w http.ResponseWriter, r *http.Request, b []byte, cacheControl string) {
	t := cbz.ContentType(b)
	if t == "" || len(b) > cbz.Limit {
		http.Error(w, "Invalid image", 502)
		return
	}
	w.Header().Set("Content-Type", t)
	if cacheControl != "" {
		w.Header().Set("Cache-Control", cacheControl)
		w.Header().Del("Pragma")
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	tag := fmt.Sprintf("\"%x\"", sha256.Sum256(b))
	w.Header().Set("ETag", tag)
	for _, candidate := range strings.Split(r.Header.Get("If-None-Match"), ",") {
		candidate = strings.TrimPrefix(strings.TrimSpace(candidate), "W/")
		if candidate == "*" || candidate == tag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	w.Write(b)
}
func (s Server) icon(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("pkgName")
	if strings.ContainsAny(name, `/\`) {
		http.NotFound(w, r)
		return
	}
	if name == "eu.kanade.tachiyomi.source.local" {
		b, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jJN8AAAAASUVORK5CYII=")
		reply(w, r, b, "private, max-age=3600")
		return
	}
	b, e := assets.Icons.ReadFile("icons/" + name + ".png")
	if e != nil {
		http.NotFound(w, r)
		return
	}
	reply(w, r, b, "private, max-age=3600")
}
func (s Server) thumbnail(w http.ResponseWriter, r *http.Request) {
	id, e := strconv.Atoi(r.PathValue("id"))
	if e != nil || id < 1 {
		http.NotFound(w, r)
		return
	}
	m, e := s.DB.Manga(r.Context(), id)
	if e != nil {
		http.NotFound(w, r)
		return
	}
	path := filepath.Join(s.Cache, "thumbnails", strconv.Itoa(id))
	const cacheControl = "private, max-age=604800"
	if m.Thumbnail == "" {
		if b, ok := readImage(path); ok {
			reply(w, r, b, cacheControl)
		} else {
			http.NotFound(w, r)
		}
		return
	}
	s.cached(w, r, path, cacheControl, func(ctx context.Context) ([]byte, error) {
		p := source.PageInfo{ImageURL: m.Thumbnail}
		adapter := s.Sources.Get(m.SourceID)
		if adapter != nil && (adapter.ID() != "0" || strings.HasPrefix(p.ImageURL, "local:")) {
			b, _, err := adapter.FetchImage(ctx, p)
			if !errors.Is(err, source.ErrUnavailable) {
				return b, err
			}
		}
		b, _, err := s.Client.FetchImage(ctx, p)
		return b, err
	})
}
func (s Server) page(w http.ResponseWriter, r *http.Request) {
	s.servePage(w, r, r.URL.Query().Get("upscale"))
}

func (s Server) rawPage(w http.ResponseWriter, r *http.Request) {
	s.servePage(w, r, "0")
}

func (s Server) servePage(w http.ResponseWriter, r *http.Request, toggle string) {
	m, e := strconv.Atoi(r.PathValue("mangaId"))
	i, ie := strconv.Atoi(r.PathValue("chapterIndex"))
	page, pe := strconv.Atoi(r.PathValue("pageIndex"))
	if e != nil || ie != nil || pe != nil || m < 1 || page < 0 {
		http.NotFound(w, r)
		return
	}
	c, e := s.DB.ChapterAt(r.Context(), m, i)
	if e != nil {
		http.NotFound(w, r)
		return
	}
	if toggle != "0" && r.Context().Err() == nil {
		s.Upscale.FocusPrefetch(c.ID)
	}
	data, err := s.loadPage(r.Context(), c, page, false)
	if err != nil {
		log.Printf("media page error manga=%d ch=%d page=%d err=%s", m, i, page, pageError(err))
	}
	if errors.Is(err, cbz.ErrPage) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "Image unavailable", http.StatusBadGateway)
		return
	}
	data, status := s.Upscale.Page(r.Context(), toggle, c.ID, page, data, func() {
		s.prefetchChapter(c.ID, page, page+1)
	})
	if cbz.ContentType(data) == "" || len(data) > cbz.Limit {
		log.Printf("media page error manga=%d ch=%d page=%d err=invalid image", m, i, page)
	}
	w.Header().Set("X-Suwayomi-Upscaled", status)
	cacheControl := ""
	if status != "skipped" {
		cacheControl = "private, max-age=86400"
	}
	reply(w, r, data, cacheControl)
	if toggle != "0" && r.Context().Err() == nil {
		end := c.PageCount
		if end > shortChapterLimit {
			end = min(end, page+prefetchWindow)
		}
		s.prefetchChapter(c.ID, page+1, end)
	}
}

func pageError(err error) string {
	var status source.HTTPError
	if errors.As(err, &status) {
		return status.Error()
	}
	switch {
	case errors.Is(err, cbz.ErrPage):
		return "page not found"
	case errors.Is(err, source.ErrUnavailable):
		return "source unavailable"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "request canceled"
	}
	switch err.Error() {
	case "upstream request failed", "upstream destination is not public", "upstream body invalid or too large", "HTTPS required for credentialed upstream request":
		return err.Error()
	}
	return "could not load page"
}

const (
	shortChapterLimit = 200
	prefetchWindow    = 16
)

func (s Server) PrefetchShortChapter(chapterID, startPage, pageCount int) {
	if pageCount <= 0 {
		return
	}
	startPage = min(max(0, startPage), pageCount-1)
	s.Upscale.FocusPrefetch(chapterID)
	if pageCount <= shortChapterLimit {
		s.prefetchChapter(chapterID, startPage, pageCount)
		s.prefetchChapter(chapterID, 0, startPage)
	} else {
		s.prefetchChapter(chapterID, startPage, startPage+min(prefetchWindow, pageCount-startPage))
	}
}

func (s Server) prefetchChapter(chapter, start, end int) {
	s.Upscale.Prefetch(chapter, start, end, func(ctx context.Context, id, index int) ([]byte, error) {
		c, err := s.DB.Chapter(ctx, id)
		if err != nil {
			return nil, err
		}
		return s.loadPage(ctx, c, index, true)
	})
}

func (s Server) loadPage(ctx context.Context, c db.Chapter, page int, background bool) ([]byte, error) {
	if c.CBZ != "" {
		b, _, e := cbz.Read(s.Downloads.Dir, c.CBZ, page)
		if e == nil || errors.Is(e, cbz.ErrPage) {
			return b, e
		}
	}
	path := filepath.Join(s.Cache, "pages", strconv.Itoa(c.ID), strconv.Itoa(page))
	if data, ok := readImage(path); ok {
		return data, nil
	}
	return s.loadCached(ctx, path, func(ctx context.Context) ([]byte, error) { return s.loadRemotePage(ctx, c, page, background) })
}

func (s Server) loadRemotePage(ctx context.Context, c db.Chapter, page int, background bool) ([]byte, error) {
	title, err := s.DB.Manga(ctx, c.MangaID)
	if err != nil {
		return nil, err
	}
	adapter := s.Sources.Get(title.SourceID)
	if adapter == nil {
		return nil, source.ErrUnavailable
	}
	var pages []db.Page
	if background {
		// Chapter resolution already populated the page list. Avoid competing
		// with foreground chapter resolution for the downloader's lock.
		pages, err = s.DB.Pages(ctx, c.ID)
	} else {
		pages, err = s.Downloads.PageList(ctx, c, adapter)
	}
	if err != nil {
		return nil, err
	}
	if page >= len(pages) {
		return nil, cbz.ErrPage
	}
	data, _, err := adapter.FetchImage(ctx, pages[page])
	return data, err
}
func (s Server) cached(w http.ResponseWriter, r *http.Request, path, cacheControl string, load func(context.Context) ([]byte, error)) {
	b, e := s.loadCached(r.Context(), path, load)
	if errors.Is(e, cbz.ErrPage) {
		http.Error(w, "Page not found", 404)
		return
	}
	if e != nil {
		http.Error(w, "Image unavailable", 502)
		return
	}
	reply(w, r, b, cacheControl)
}

func (s Server) loadCached(ctx context.Context, path string, load func(context.Context) ([]byte, error)) ([]byte, error) {
	if b, ok := readImage(path); ok {
		return b, nil
	}
	if s.flights == nil {
		return load(ctx)
	}
	result := s.flights.DoChan(path, func() (any, error) {
		if data, ok := readImage(path); ok {
			return data, nil
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		data, err := load(ctx)
		if err == nil {
			_ = StoreImage(path, data)
		}
		return data, err
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case out := <-result:
		if out.Err != nil {
			return nil, out.Err
		}
		return out.Val.([]byte), nil
	}
}

func readImage(path string) ([]byte, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, cbz.Limit+1))
	return b, err == nil && len(b) <= cbz.Limit && cbz.ContentType(b) != ""
}

func StoreImage(path string, b []byte) error {
	if len(b) > cbz.Limit || cbz.ContentType(b) == "" {
		return errors.New("invalid image")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".image-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

// WithoutRedirects checks media paths before the top-level ServeMux can normalize them.
func WithoutRedirects(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clean := path.Clean(r.URL.Path)
		if clean == "/api/v1" || (strings.HasPrefix(r.URL.Path, "/api/v1/") || strings.HasPrefix(clean, "/api/v1/")) && clean != r.URL.Path {
			if strings.HasPrefix(r.URL.Path, "/api/v1/manga/") || strings.HasPrefix(clean, "/api/v1/manga/") {
				setMangaCacheDefaults(w.Header())
			}
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
