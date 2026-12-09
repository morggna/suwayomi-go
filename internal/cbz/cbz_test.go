package cbz

import (
	"archive/zip"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestAtomicPublish(t *testing.T) {
	dir := t.TempDir()
	path := "Source/Title/Chapter.cbz"
	image := []byte{255, 216, 255, 224, 0, 16}
	bad := errors.New("fixture failure")
	e := Write(dir, path, 2, func(i int) ([]byte, string, error) {
		if i == 1 {
			return nil, "", bad
		}
		return image, "image/jpeg", nil
	})
	if !errors.Is(e, bad) {
		t.Fatal(e)
	}
	if _, e = os.Stat(filepath.Join(dir, path)); !os.IsNotExist(e) {
		t.Fatal("partial archive visible")
	}
	entries, e := os.ReadDir(filepath.Join(dir, "Source/Title"))
	if e != nil || len(entries) != 0 {
		t.Fatal("temporary file left behind", e)
	}
	load := func(int) ([]byte, string, error) { return image, "image/jpeg", nil }
	if e = Write(dir, path, 2, load); e != nil {
		t.Fatal(e)
	}
	if e = Write(dir, path, 1, load); !errors.Is(e, os.ErrExist) {
		t.Fatal("existing archive replaced", e)
	}
	reader, e := zip.OpenReader(filepath.Join(dir, path))
	if e != nil {
		t.Fatal(e)
	}
	defer reader.Close()
	if len(reader.File) != 2 || reader.File[0].Name != "001.jpg" || reader.File[1].Name != "002.jpg" {
		t.Fatal("unexpected ZIP members")
	}
	if _, _, e = Read(dir, "../outside.cbz", 0); e == nil {
		t.Fatal("read escaped download root")
	}
}
