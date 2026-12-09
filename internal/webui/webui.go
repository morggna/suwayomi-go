package webui

import (
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"suwayomi-go/internal/auth"
	"suwayomi-go/internal/config"
	"suwayomi-go/internal/db"
	"suwayomi-go/internal/source"
	"suwayomi-go/internal/upscale"
	"suwayomi-go/web"
)

type Server struct {
	Upscale     *upscale.Engine
	Auth        auth.Auth
	Preferences *config.Preferences
	Sources     *source.Registry
	DB          *db.DB
	Started     time.Time
	settingsMu  sync.Mutex
}

func (s *Server) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/web/status", s.Auth.Protect(http.HandlerFunc(s.status)))
	mux.Handle("POST /api/v1/web/upscale", s.Auth.Protect(http.HandlerFunc(s.saveUpscale)))
	mux.Handle("GET /api/v1/web/sources/prefs", s.Auth.Protect(http.HandlerFunc(s.sources)))
	mux.Handle("POST /api/v1/web/sources/{sourceId}/prefs", s.Auth.Protect(http.HandlerFunc(s.save)))
	dist, _ := fs.Sub(web.Files, "dist")
	index, _ := fs.ReadFile(dist, "index.html")
	assets := http.FileServerFS(dist)
	mux.Handle("GET /favicon.svg", assets)
	mux.HandleFunc("/assets/", func(w http.ResponseWriter, r *http.Request) {
		if st, err := fs.Stat(dist, strings.TrimPrefix(r.URL.Path, "/")); err != nil || st.IsDir() {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		assets.ServeHTTP(w, r)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead || r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/health" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' blob: data:; style-src 'self' 'unsafe-inline'; object-src 'none'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		if r.Method == http.MethodGet {
			w.Write(index)
		}
	})
}

func LoadSettings(s upscale.Settings, values map[string]string) upscale.Settings {
	if v, err := strconv.ParseBool(values["upscale_enabled"]); err == nil {
		s.Enabled = v
	}
	if v, err := strconv.Atoi(values["upscale_max_width"]); err == nil && v >= 1 && v <= 10000 {
		s.MaxWidth = v
	}
	if v, err := strconv.Atoi(values["upscale_webp_quality"]); err == nil && v >= 1 && v <= 100 {
		s.Quality = v
	}
	return s
}

func reply(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(data)
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	var titles, chapters, downloaded int
	if err := s.DB.QueryRowContext(r.Context(), `SELECT (SELECT count(*) FROM mangas WHERE in_library=1), count(*), coalesce(sum(is_downloaded),0) FROM chapters`).Scan(&titles, &chapters, &downloaded); err != nil {
		http.Error(w, "Stats unavailable", 500)
		return
	}
	settings := s.Upscale.Settings()
	var rss int64
	if data, err := os.ReadFile("/proc/self/status"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "VmRSS:") {
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					rss, _ = strconv.ParseInt(fields[1], 10, 64)
				}
				break
			}
		}
	}
	reply(w, map[string]any{"libraryCount": titles, "chapterCount": chapters, "downloadedCount": downloaded, "uptime": int64(time.Since(s.Started).Seconds()), "memoryRSS": rss * 1024, "upscaleEnabled": settings.Enabled, "upscaleMaxWidth": settings.MaxWidth, "upscaleMaxPixels": settings.MaxPixels, "upscaleWebPQuality": settings.Quality, "upscaleResidentActive": s.Upscale.ResidentActive(), "upscaleIdleTTL": settings.IdleTTL})
}

func decode(r *http.Request, w http.ResponseWriter, value any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	d.DisallowUnknownFields()
	return d.Decode(value) == nil && d.Decode(new(any)) == io.EOF
}

func (s *Server) saveUpscale(w http.ResponseWriter, r *http.Request) {
	var patch struct {
		Enabled *bool `json:"upscaleEnabled"`
		Width   *int  `json:"upscaleMaxWidth"`
		Quality *int  `json:"upscaleWebPQuality"`
	}
	if !decode(r, w, &patch) {
		http.Error(w, "Invalid upscale settings", 400)
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	settings := s.Upscale.Settings()
	if patch.Enabled != nil {
		settings.Enabled = *patch.Enabled
	}
	if patch.Width != nil {
		settings.MaxWidth = *patch.Width
	}
	if patch.Quality != nil {
		settings.Quality = *patch.Quality
	}
	if settings.MaxWidth > 10000 || settings.Validate() != nil {
		http.Error(w, "Invalid upscale settings", 400)
		return
	}
	if err := s.Preferences.Set("server", map[string]string{"upscale_enabled": strconv.FormatBool(settings.Enabled), "upscale_max_width": strconv.Itoa(settings.MaxWidth), "upscale_webp_quality": strconv.Itoa(settings.Quality)}); err != nil {
		http.Error(w, "Could not save settings", 500)
		return
	}
	s.Upscale.SetDisplaySettings(settings)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) sources(w http.ResponseWriter, r *http.Request) {
	items := []any{}
	for _, adapter := range s.Sources.All() {
		if adapter.ID() == "0" {
			continue
		}
		fields := []any{}
		values := s.Preferences.Get(adapter.ID())
		for _, field := range adapter.PrefSchema() {
			value := values[field.Key]
			if urlPreference(field) && !cleanSourceURL(value) {
				value = ""
			}
			set := value != ""
			if field.Secret {
				value = ""
			} else if !set {
				value = field.Default
			}
			if urlPreference(field) && !cleanSourceURL(value) {
				value = ""
			}
			fields = append(fields, map[string]any{"key": field.Key, "label": field.Label, "kind": field.Kind, "secret": field.Secret, "isSet": set, "hasSecret": field.Secret && set, "isCustom": !field.Secret && set && value != field.Default, "value": value, "default": field.Default, "options": field.Options})
		}
		items = append(items, map[string]any{"id": adapter.ID(), "name": adapter.DisplayName(), "iconUrl": "/api/v1/extension/icon/" + adapter.PkgName(), "fields": fields})
	}
	reply(w, items)
}

func urlPreference(field source.PrefField) bool {
	return field.Kind == "url" || field.Kind == "select_or_custom" || field.Key == "mirror" || field.Key == "image_origin" || field.Key == "image_cdn" || field.Key == "api_origin"
}

func cleanSourceURL(value string) bool {
	if value == "" {
		return true
	}
	u, err := url.Parse(value)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && !strings.ContainsAny(value, "?#\\ \t\r\n")
}

func (s *Server) save(w http.ResponseWriter, r *http.Request) {
	adapter := s.Sources.Get(r.PathValue("sourceId"))
	if adapter == nil || adapter.ID() == "0" {
		http.NotFound(w, r)
		return
	}
	var patch map[string]string
	if !decode(r, w, &patch) || patch == nil {
		http.Error(w, "Invalid preferences", 400)
		return
	}
	fields := map[string]source.PrefField{}
	for _, field := range adapter.PrefSchema() {
		fields[field.Key] = field
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	stored := s.Preferences.Get(adapter.ID())
	mirror, changingMirror := patch["mirror"]
	previousMirror := stored["mirror"]
	if previousMirror == "" {
		previousMirror = fields["mirror"].Default
	}
	changingMirror = changingMirror && strings.TrimSpace(mirror) != strings.TrimSpace(previousMirror)
	if origin, ok := patch["api_origin"]; ok {
		previous := stored["api_origin"]
		if previous == "" {
			previous = fields["api_origin"].Default
		}
		changingMirror = changingMirror || strings.TrimSpace(origin) != strings.TrimSpace(previous)
	}
	for key, value := range patch {
		field, ok := fields[key]
		if !ok {
			http.Error(w, "Unknown preference", 400)
			return
		}
		if urlPreference(field) && !cleanSourceURL(value) {
			http.Error(w, "Source URLs require a scheme and host with an optional path", 400)
			return
		}
		if field.Secret && strings.TrimSpace(value) == "" && !changingMirror {
			delete(patch, key)
		}
	}
	if changingMirror {
		for key, field := range fields {
			if field.Secret && strings.TrimSpace(patch[key]) == "" {
				patch[key] = ""
			}
		}
	}
	if err := s.Preferences.Set(adapter.ID(), patch); err != nil {
		http.Error(w, "Could not save preferences", 500)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
