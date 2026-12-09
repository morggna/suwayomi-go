package upscale

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	_ "golang.org/x/image/webp"
	"suwayomi-go/internal/cbz"
)

type Settings struct {
	Enabled           bool   `toml:"upscale_enabled"`
	Binary            string `toml:"upscale_binary"`
	ModelDir          string `toml:"upscale_model_dir"`
	Scale             int    `toml:"upscale_scale"`
	Noise             int    `toml:"upscale_noise"`
	MaxWidth          int    `toml:"upscale_max_width"`
	MaxPixels         int    `toml:"upscale_max_pixels"`
	Concurrency       int    `toml:"upscale_concurrency"`
	Timeout           int    `toml:"upscale_timeout_secs"`
	ForegroundTimeout int    `toml:"upscale_fg_timeout_secs"`
	Quality           int    `toml:"upscale_webp_quality"`
	IdleTTL           int    `toml:"upscale_idle_ttl_secs"`
	CacheMaxMB        int    `toml:"upscale_cache_max_mb"`
}

func Defaults() Settings {
	return Settings{true, "/usr/local/bin/suwayomi-upscale-worker", "/usr/local/share/suwayomi-upscale", 2, 1, 1800, 6000000, 3, 25, 8, 84, 300, 10240}
}

func (s Settings) Validate() error {
	if s.Binary == "" || s.ModelDir == "" || s.Scale != 2 || s.Noise < -1 || s.Noise > 3 || s.MaxWidth < 1 || s.MaxPixels < 1 || s.MaxPixels > 16000000 || s.Concurrency < 1 || s.Concurrency > 8 || s.Timeout < 1 || s.Quality < 1 || s.Quality > 100 || s.IdleTTL < 1 || s.IdleTTL > 86400 {
		return errors.New("invalid upscale configuration")
	}
	if s.CacheMaxMB != 0 && (s.CacheMaxMB < 64 || int64(s.CacheMaxMB) > math.MaxInt64/(1<<20)) {
		return errors.New("upscale cache cap must be at least 64 MiB or zero")
	}
	if s.ForegroundTimeout < 1 || int64(s.ForegroundTimeout) > math.MaxInt64/int64(time.Second) {
		return errors.New("invalid foreground upscale timeout")
	}
	return nil
}

type Engine struct {
	settings    Settings
	cache       string
	enabled     atomic.Bool
	width       atomic.Int64
	quality     atomic.Int64
	lastWarning atomic.Int64
	queue       renderQueue
	run         func(context.Context, []byte, string) ([]byte, error)
	prefetch    *prefetchQueue
	resident    *residentWorker
	cacheMu     sync.Mutex
	cacheWrites atomic.Int64
	pruning     atomic.Bool
}

func New(s Settings, cache string) *Engine {
	e := &Engine{settings: s, cache: cache}
	e.enabled.Store(s.Enabled)
	e.width.Store(int64(s.MaxWidth))
	e.quality.Store(int64(s.Quality))
	e.resident = &residentWorker{ttl: time.Duration(s.IdleTTL) * time.Second, start: func(socket string) *exec.Cmd {
		cmd := exec.Command(s.Binary, socket, s.ModelDir)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "XDG_CACHE_HOME=" + cache}
		return cmd
	}}
	e.run = e.transform
	return e
}
func (e *Engine) ResidentActive() bool  { return e.resident.available() }
func (e *Engine) Enabled() bool         { return e != nil && e.enabled.Load() }
func (e *Engine) SetEnabled(value bool) { e.enabled.Store(value) }

func (e *Engine) Settings() Settings {
	s := e.settings
	s.Enabled, s.MaxWidth, s.Quality = e.Enabled(), int(e.width.Load()), int(e.quality.Load())
	return s
}

func (e *Engine) SetDisplaySettings(s Settings) {
	e.width.Store(int64(s.MaxWidth))
	e.quality.Store(int64(s.Quality))
	e.SetEnabled(s.Enabled)
}

type qualityKey struct{}

var errForegroundBudget = errors.New("foreground upscale budget expired")

func (e *Engine) Page(ctx context.Context, toggle string, chapter, page int, original []byte, onDeferred ...func()) ([]byte, string) {
	if !e.Enabled() || toggle == "0" {
		return original, "0"
	}
	ctx, cancel := context.WithTimeoutCause(ctx, time.Duration(e.settings.ForegroundTimeout)*time.Second, errForegroundBudget)
	defer cancel()
	data, status := e.page(ctx, toggle, chapter, page, original, false)
	if status == "deferred" {
		for _, enqueue := range onDeferred {
			enqueue()
		}
		return original, "skipped"
	}
	return data, status
}

func (e *Engine) page(ctx context.Context, toggle string, chapter, page int, original []byte, background bool) ([]byte, string) {
	if !e.Enabled() || toggle == "0" {
		return original, "0"
	}
	format := cbz.ContentType(original)
	if format != "image/jpeg" && format != "image/png" && format != "image/webp" {
		return original, "skipped"
	}
	if animated(original, format) {
		return original, "skipped"
	}
	meta, _, err := image.DecodeConfig(bytes.NewReader(original))
	if err != nil || meta.Width < 1 || meta.Height < 1 || meta.Width > int(e.width.Load()) || meta.Height > e.settings.MaxPixels/meta.Width {
		return original, "skipped"
	}
	hash := sha256.New()
	quality := int(e.quality.Load())
	fmt.Fprintf(hash, "resident-animevideov3-v2/%s/%s/%d/%d/%d/", e.settings.Binary, e.settings.ModelDir, e.settings.Scale, e.settings.Noise, quality)
	hash.Write(original)
	path := filepath.Join(e.cache, "pages-upscaled", strconv.Itoa(chapter), fmt.Sprintf("%d-%x.webp", page, hash.Sum(nil)[:10]))
	if cached := e.readWebP(path); cached != nil {
		return cached, "1"
	}
	renderCtx, release, err := e.queue.acquire(ctx, background)
	if err != nil {
		if errors.Is(err, errForegroundQueueFull) || errors.Is(context.Cause(ctx), errForegroundBudget) {
			return original, "deferred"
		}
		return original, "skipped"
	}
	ctx = renderCtx
	defer release()
	// Concurrent requests for the same page reuse the queued render's output.
	if cached := e.readWebP(path); cached != nil {
		return cached, "1"
	}
	if background {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(e.settings.Timeout)*time.Second)
		defer cancel()
	}
	result, err := e.run(context.WithValue(ctx, qualityKey{}, quality), original, format)
	if errors.Is(context.Cause(ctx), errForegroundBudget) {
		return original, "deferred"
	}
	if background && errors.Is(ctx.Err(), context.Canceled) {
		return original, "preempted"
	}
	if err != nil {
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			e.warn("timeout")
		case errors.Is(ctx.Err(), context.Canceled):
		case errors.Is(err, errOutputSize):
			e.warn("size")
		default:
			e.warn("exec")
		}
		return original, "skipped"
	}
	if len(result) > cbz.Limit || cbz.ContentType(result) != "image/webp" {
		e.warn("size")
		return original, "skipped"
	}
	out, _, err := image.DecodeConfig(bytes.NewReader(result))
	if err != nil || out.Width != meta.Width*e.settings.Scale || out.Height != meta.Height*e.settings.Scale {
		e.warn("size")
		return original, "skipped"
	}
	e.cacheMu.Lock()
	err = writeAtomic(path, result)
	e.cacheMu.Unlock()
	if err != nil {
		e.warn("cache")
	} else if e.settings.CacheMaxMB > 0 {
		e.cacheWrites.Add(1)
		e.schedulePrune()
	}
	return result, "1"
}

func (e *Engine) warn(reason string) {
	now, last := time.Now().Unix(), e.lastWarning.Load()
	if now-last >= 60 && e.lastWarning.CompareAndSwap(last, now) {
		log.Printf("upscaler warning: %s", reason)
	}
}

func animated(data []byte, format string) bool {
	if format == "image/webp" {
		return len(data) > 20 && string(data[12:16]) == "VP8X" && data[20]&2 != 0
	}
	if format == "image/png" {
		for i := 8; i+12 <= len(data); {
			size := uint64(binary.BigEndian.Uint32(data[i : i+4]))
			if size > uint64(len(data)-i-12) {
				break
			}
			switch string(data[i+4 : i+8]) {
			case "acTL":
				return true
			case "IDAT":
				return false
			}
			i += 12 + int(size)
		}
	}
	return false
}

func (e *Engine) transform(ctx context.Context, b []byte, _ string) ([]byte, error) {
	quality, ok := ctx.Value(qualityKey{}).(int)
	if !ok {
		quality = int(e.quality.Load())
	}
	return e.resident.render(ctx, b, quality, e.settings.Scale, e.settings.Noise)
}

var errOutputSize = errors.New("invalid or oversized upscale output")

func (e *Engine) readWebP(path string) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, cbz.Limit+1))
	if err != nil || len(b) > cbz.Limit || cbz.ContentType(b) != "image/webp" {
		return nil
	}
	if info, err := f.Stat(); err == nil && time.Since(info.ModTime()) > time.Hour {
		e.cacheMu.Lock()
		if current, err := os.Lstat(path); err == nil && os.SameFile(info, current) && time.Since(current.ModTime()) > time.Hour {
			now := time.Now()
			_ = os.Chtimes(path, now, now)
		}
		e.cacheMu.Unlock()
	}
	return b
}

func writeAtomic(path string, b []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".upscale-")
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
