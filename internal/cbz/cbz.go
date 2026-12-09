package cbz

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/sys/unix"
)

const Limit = 30 << 20

var ErrPage = errors.New("page not found")

func ContentType(b []byte) string {
	t := http.DetectContentType(b)
	switch t {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp", "image/x-icon":
		return t
	}
	if len(b) >= 16 && string(b[4:8]) == "ftyp" && (string(b[8:12]) == "avif" || string(b[8:12]) == "avis") {
		return "image/avif"
	}
	return ""
}
func extension(t string) string {
	switch t {
	case "image/jpeg":
		return ".jpg"
	case "image/x-icon":
		return ".ico"
	default:
		return "." + strings.TrimPrefix(t, "image/")
	}
}
func entries(r *zip.Reader) []*zip.File {
	list := []*zip.File{}
	for _, f := range r.File {
		if strings.HasPrefix(f.Name, "__MACOSX/") || f.FileInfo().IsDir() {
			continue
		}
		switch strings.ToLower(filepath.Ext(f.Name)) {
		case ".jpg", ".jpeg", ".png", ".webp", ".gif", ".avif", ".bmp", ".ico":
			list = append(list, f)
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list
}
func open(root, path string) (*os.File, *zip.Reader, error) {
	store, e := os.OpenRoot(root)
	if e != nil {
		return nil, nil, e
	}
	defer store.Close()
	f, e := store.Open(path)
	if e != nil {
		return nil, nil, e
	}
	st, e := f.Stat()
	if e != nil {
		f.Close()
		return nil, nil, e
	}
	if !st.Mode().IsRegular() {
		f.Close()
		return nil, nil, errors.New("invalid CBZ file")
	}
	r, e := zip.NewReader(f, st.Size())
	if e != nil {
		f.Close()
		return nil, nil, e
	}
	return f, r, nil
}
func Count(root, path string) (int, error) {
	f, r, e := open(root, path)
	if e != nil {
		return 0, e
	}
	defer f.Close()
	return len(entries(r)), nil
}
func Read(root, path string, index int) ([]byte, string, error) {
	f, z, e := open(root, path)
	if e != nil {
		return nil, "", e
	}
	defer f.Close()
	list := entries(z)
	if index < 0 || index >= len(list) {
		return nil, "", ErrPage
	}
	p := list[index]
	if p.UncompressedSize64 > Limit {
		return nil, "", errors.New("CBZ page too large")
	}
	r, e := p.Open()
	if e != nil {
		return nil, "", e
	}
	defer r.Close()
	b, e := io.ReadAll(io.LimitReader(r, Limit+1))
	if e != nil || len(b) > Limit {
		return nil, "", errors.New("invalid CBZ page")
	}
	t := ContentType(b)
	if t == "" {
		return nil, "", errors.New("invalid image")
	}
	return b, t, nil
}

// Write publishes only a closed ZIP. Existing files are protected from collisions.
func Write(root, path string, count int, load func(int) ([]byte, string, error)) error {
	if count < 1 {
		return errors.New("chapter has no pages")
	}
	store, e := os.OpenRoot(root)
	if e != nil {
		return e
	}
	defer store.Close()
	dir := filepath.Dir(path)
	if !filepath.IsLocal(path) {
		return errors.New("invalid download path")
	}
	current := "."
	for _, part := range strings.Split(dir, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		if e = store.Mkdir(current, 0755); e != nil && !errors.Is(e, os.ErrExist) {
			return e
		}
	}
	targetDir, e := store.Open(dir)
	if e != nil {
		return e
	}
	defer targetDir.Close()
	// Anchor publication to the opened directory on Linux (Go 1.24 Root lacks Rename).
	anchored := fmt.Sprintf("/proc/self/fd/%d", targetDir.Fd())
	f, e := os.CreateTemp(anchored, ".chapter-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	defer f.Close()
	z := zip.NewWriter(f)
	width := max(3, len(fmt.Sprint(count)))
	for i := range count {
		b, _, e := load(i)
		if e != nil {
			return e
		}
		t := ContentType(b)
		if t == "" || len(b) > Limit {
			return errors.New("invalid chapter image")
		}
		w, e := z.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("%0*d%s", width, i+1, extension(t)), Method: zip.Store})
		if e != nil {
			return e
		}
		if _, e = w.Write(b); e != nil {
			return e
		}
	}
	if e = z.Close(); e != nil {
		return e
	}
	if e = f.Sync(); e != nil {
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	target := filepath.Base(path)
	fd := int(targetDir.Fd())
	e = unix.Renameat2(fd, filepath.Base(f.Name()), fd, target, unix.RENAME_NOREPLACE)
	if errors.Is(e, unix.ENOSYS) || errors.Is(e, unix.EINVAL) || errors.Is(e, unix.EOPNOTSUPP) {
		// Some filesystems do not implement no-replace rename.
		return os.Link(f.Name(), filepath.Join(anchored, target))
	}
	return e
}
