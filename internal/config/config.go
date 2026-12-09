package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"github.com/pelletier/go-toml/v2"
	"golang.org/x/crypto/bcrypt"
	"suwayomi-go/internal/upscale"
)

type Config struct {
	upscale.Settings
	BindAddr         string `toml:"bind_addr"`
	Port             int    `toml:"port"`
	DataDir          string `toml:"data_dir"`
	CacheDir         string `toml:"cache_dir"`
	DownloadsDir     string `toml:"downloads_dir"`
	AuthMode         string `toml:"auth_mode"`
	AuthUsername     string `toml:"auth_username"`
	AuthPasswordHash string `toml:"auth_password_hash"`
	JWTSecret        string `toml:"jwt_secret"`
	HTTPProxy        string `toml:"http_proxy"`
}

func Load() (Config, error) {
	c := Config{Settings: upscale.Defaults(), BindAddr: "127.0.0.1", Port: 4567, DataDir: "./data", DownloadsDir: "/downloads/mangas", AuthMode: "UI_LOGIN"}
	if v, ok := os.LookupEnv("SUWAYOMI_GO_DATA_DIR"); ok {
		c.DataDir = v
	}
	path := filepath.Join(c.DataDir, "config.toml")
	if b, e := os.ReadFile(path); e == nil {
		if toml.Unmarshal(b, &c) != nil {
			return c, errors.New("invalid config.toml")
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return c, e
	}
	for k, p := range map[string]*string{"BIND_ADDR": &c.BindAddr, "DATA_DIR": &c.DataDir, "CACHE_DIR": &c.CacheDir, "DOWNLOADS_DIR": &c.DownloadsDir, "AUTH_MODE": &c.AuthMode, "AUTH_USERNAME": &c.AuthUsername, "AUTH_PASSWORD_HASH": &c.AuthPasswordHash, "JWT_SECRET": &c.JWTSecret, "HTTP_PROXY": &c.HTTPProxy} {
		if v, ok := os.LookupEnv("SUWAYOMI_GO_" + k); ok {
			*p = v
		}
	}
	if v, ok := os.LookupEnv("SUWAYOMI_GO_PORT"); ok {
		p, e := strconv.Atoi(v)
		if e != nil {
			return c, errors.New("invalid port")
		}
		c.Port = p
	}
	if c.Port < 1 || c.Port > 65535 || c.DataDir == "" || c.DownloadsDir == "" {
		return c, errors.New("invalid server configuration")
	}
	if c.AuthMode != "UI_LOGIN" && c.AuthMode != "NONE" {
		return c, errors.New("invalid auth mode")
	}
	if v, ok := os.LookupEnv("SUWAYOMI_GO_AUTH_PASSWORD"); ok {
		if v == "" {
			return c, errors.New("empty password")
		}
		h, e := bcrypt.GenerateFromPassword([]byte(v), bcrypt.DefaultCost)
		if e != nil {
			return c, e
		}
		c.AuthPasswordHash = string(h)
	}
	if c.AuthMode == "UI_LOGIN" {
		if _, e := bcrypt.Cost([]byte(c.AuthPasswordHash)); c.AuthUsername == "" || e != nil {
			return c, errors.New("UI_LOGIN requires a username and bcrypt password")
		}
	}
	if c.CacheDir == "" {
		c.CacheDir = filepath.Join(c.DataDir, "cache")
	}
	if v, ok := os.LookupEnv("SUWAYOMI_GO_UPSCALE_ENABLED"); ok {
		enabled, e := strconv.ParseBool(v)
		if e != nil {
			return c, errors.New("invalid upscale enabled setting")
		}
		c.Enabled = enabled
	}
	if v, ok := os.LookupEnv("SUWAYOMI_GO_UPSCALE_FG_TIMEOUT_SECS"); ok {
		seconds, err := strconv.Atoi(v)
		if err != nil {
			return c, errors.New("invalid foreground upscale timeout")
		}
		c.ForegroundTimeout = seconds
	}
	for key, target := range map[string]*string{"BINARY": &c.Binary, "MODEL_DIR": &c.ModelDir} {
		if v, ok := os.LookupEnv("SUWAYOMI_GO_UPSCALE_" + key); ok {
			*target = v
		}
	}
	qualityKey := "WEBP_QUALITY"
	if _, ok := os.LookupEnv("SUWAYOMI_GO_UPSCALE_QUALITY"); ok {
		qualityKey = "QUALITY"
	}
	for key, target := range map[string]*int{"SCALE": &c.Scale, "NOISE": &c.Noise, "MAX_WIDTH": &c.MaxWidth, "MAX_PIXELS": &c.MaxPixels, "CONCURRENCY": &c.Concurrency, "TIMEOUT_SECS": &c.Timeout, qualityKey: &c.Quality, "IDLE_TTL_SECS": &c.IdleTTL, "CACHE_MAX_MB": &c.CacheMaxMB} {
		if v, ok := os.LookupEnv("SUWAYOMI_GO_UPSCALE_" + key); ok {
			n, e := strconv.Atoi(v)
			if e != nil {
				return c, fmt.Errorf("invalid upscale %s", key)
			}
			*target = n
		}
	}
	if e := c.Settings.Validate(); e != nil {
		return c, e
	}
	for _, d := range []string{c.DataDir, c.CacheDir} {
		if e := os.MkdirAll(d, 0700); e != nil {
			return c, e
		}
	}
	if c.JWTSecret == "" {
		p := filepath.Join(c.DataDir, "jwt.secret")
		b, e := readPrivate(p)
		if errors.Is(e, os.ErrNotExist) {
			b = []byte(hex.EncodeToString(randBytes()))
			e = exclusive(p, b)
			if errors.Is(e, os.ErrExist) {
				b, e = readPrivate(p)
			}
		}
		if e != nil {
			return c, e
		}
		c.JWTSecret = string(b)
	}
	if len(c.JWTSecret) < 32 {
		return c, errors.New("JWT secret must be at least 32 bytes")
	}
	return c, nil
}

func randBytes() []byte { b := make([]byte, 32); rand.Read(b); return b }

func readPrivate(p string) ([]byte, error) {
	f, e := os.Open(p)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil {
		return nil, e
	}
	if !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
		return nil, fmt.Errorf("%s requires mode 0600", filepath.Base(p))
	}
	return io.ReadAll(f)
}

func exclusive(path string, b []byte) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".private-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(b)
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Link(f.Name(), path)
}

type Preferences struct {
	mu     sync.RWMutex
	path   string
	values map[string]map[string]string
}

func OpenPreferences(dir string) (*Preferences, error) {
	p := &Preferences{path: filepath.Join(dir, "source_prefs.json"), values: map[string]map[string]string{}}
	b, e := readPrivate(p.path)
	if errors.Is(e, os.ErrNotExist) {
		return p, nil
	}
	if e != nil {
		return nil, e
	}
	if json.Unmarshal(b, &p.values) != nil || p.values == nil {
		return nil, errors.New("invalid source preferences")
	}
	return p, nil
}

func (p *Preferences) Get(id string) map[string]string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	result := map[string]string{}
	for k, v := range p.values[id] {
		result[k] = v
	}
	return result
}

func (p *Preferences) Set(id string, patch map[string]string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	next := map[string]map[string]string{}
	for k, v := range p.values {
		next[k] = v
	}
	m := map[string]string{}
	for k, v := range next[id] {
		m[k] = v
	}
	for k, v := range patch {
		m[k] = v
	}
	next[id] = m
	b, e := json.MarshalIndent(next, "", "  ")
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(p.path), ".prefs-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(b)
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	if e = os.Rename(f.Name(), p.path); e != nil {
		return e
	}
	p.values = next
	return nil
}
