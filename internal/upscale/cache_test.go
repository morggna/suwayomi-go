package upscale

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPruneCacheEvictsOldestToTarget(t *testing.T) {
	e := New(Defaults(), t.TempDir())
	root := filepath.Join(e.cache, "pages-upscaled")
	now := time.Now()
	files := []string{"1/oldest.webp", "2/older.webp", "2/new.webp", "2/recent-hit.webp"}
	for i, name := range files {
		path := filepath.Join(root, name)
		data := make([]byte, 30)
		copy(data, "RIFF\x16\x00\x00\x00WEBPVP8L")
		if err := writeAtomic(path, data); err != nil {
			t.Fatal(err)
		}
		mtime := now.Add(time.Duration(i-10) * time.Hour)
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	if e.readWebP(filepath.Join(root, files[0])) == nil {
		t.Fatal("expected cache hit")
	}
	if err := e.pruneCache(100); err != nil {
		t.Fatal(err)
	}
	for i, name := range files {
		_, err := os.Stat(filepath.Join(root, name))
		if (i == 1 || i == 2) && !os.IsNotExist(err) || (i == 0 || i == 3) && err != nil {
			t.Fatalf("unexpected eviction result for %s: %v", name, err)
		}
	}
	if err := writeAtomic(filepath.Join(root, "3/old.webp"), make([]byte, 60)); err != nil {
		t.Fatal(err)
	}
	old := now.Add(-24 * time.Hour)
	if err := os.Chtimes(filepath.Join(root, "3/old.webp"), old, old); err != nil {
		t.Fatal(err)
	}
	if err := e.pruneCache(100); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "3")); !os.IsNotExist(err) {
		t.Fatalf("empty chapter directory remains: %v", err)
	}
}
