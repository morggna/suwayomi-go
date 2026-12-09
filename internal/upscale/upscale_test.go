package upscale

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/png"
	"testing"
)

func pngFixture(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestSkipAndFallback(t *testing.T) {
	settings := Defaults()
	engine := New(settings, t.TempDir())
	calls := 0
	engine.run = func(context.Context, []byte, string) ([]byte, error) {
		calls++
		return nil, errors.New("fixture failure")
	}
	small := pngFixture(t, 20, 30)
	fixtures := []struct {
		name, toggle, status string
		data                 []byte
		calls                int
	}{
		{"query bypass", "0", "0", small, 0},
		{"at width limit reaches renderer", "", "skipped", pngFixture(t, 1800, 2), 1},
		{"above width limit", "", "skipped", pngFixture(t, 1801, 2), 0},
		{"tall page", "", "skipped", pngFixture(t, 1000, 6001), 0},
		{"animated GIF", "", "skipped", []byte("GIF89a"), 0},
		{"fallback", "1", "skipped", small, 1},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			calls = 0
			got, status := engine.Page(context.Background(), fixture.toggle, 1, 1, fixture.data)
			if !bytes.Equal(got, fixture.data) || status != fixture.status || calls != fixture.calls {
				t.Fatalf("status=%q calls=%d", status, calls)
			}
		})
	}
	engine.SetEnabled(false)
	if _, status := engine.Page(context.Background(), "1", 1, 1, small); status != "0" {
		t.Fatal(status)
	}
}

func TestCacheHit(t *testing.T) {
	// Lossless 2×2 WebP encoded from a solid red PNG.
	webp, err := base64.StdEncoding.DecodeString("UklGRhwAAABXRUJQVlA4TA8AAAAvAUAAAAcQ/Y/+ByKi/wEA")
	if err != nil {
		t.Fatal(err)
	}
	engine := New(Defaults(), t.TempDir())
	calls := 0
	engine.run = func(context.Context, []byte, string) ([]byte, error) { calls++; return webp, nil }
	input := pngFixture(t, 1, 1)
	for range 2 {
		if out, status := engine.Page(context.Background(), "", 1, 1, input); status != "1" || !bytes.Equal(out, webp) {
			t.Fatal("missing upscaled output", status)
		}
	}
	if calls != 1 {
		t.Fatal("cache miss on second call", calls)
	}
}
