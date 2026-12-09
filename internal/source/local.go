package source

import (
	"context"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"suwayomi-go/internal/cbz"
)

type Local struct {
	Descriptor
	root string
}

func NewLocal(downloads string) *Local {
	return &Local{Descriptor: Descriptor{SourceID: "0", SourceName: "Local source", Language: "localsourcelang", Package: "eu.kanade.tachiyomi.source.local", Release: "1.0"}, root: filepath.Join(downloads, "Local source")}
}
func (l *Local) Popular(ctx context.Context, page int) (*MangaPage, error) {
	return l.Search(ctx, page, "")
}
func (l *Local) Latest(ctx context.Context, page int) (*MangaPage, error) {
	return l.Search(ctx, page, "")
}
func (l *Local) Search(ctx context.Context, page int, q string) (*MangaPage, error) {
	root, e := os.OpenRoot(l.root)
	if os.IsNotExist(e) {
		return &MangaPage{}, nil
	}
	if e != nil {
		return nil, e
	}
	defer root.Close()
	dirs, e := fs.ReadDir(root.FS(), ".")
	if e != nil {
		return nil, e
	}
	list := []MangaDetails{}
	for _, entry := range dirs {
		if e = ctx.Err(); e != nil {
			return nil, e
		}
		if entry.IsDir() && strings.Contains(strings.ToLower(entry.Name()), strings.ToLower(q)) {
			list = append(list, MangaDetails{SourceID: l.ID(), URL: entry.Name(), Title: entry.Name()})
		}
	}
	offset := (max(1, page) - 1) * 30
	if offset < 0 || offset >= len(list) {
		return &MangaPage{}, nil
	}
	end := min(offset+30, len(list))
	return &MangaPage{list[offset:end], end < len(list)}, nil
}
func (l *Local) MangaDetails(ctx context.Context, path string) (*MangaDetails, error) {
	root, e := os.OpenRoot(l.root)
	if e != nil {
		return nil, e
	}
	defer root.Close()
	st, e := root.Stat(path)
	if e != nil {
		return nil, e
	}
	if !st.IsDir() {
		return nil, fs.ErrNotExist
	}
	return &MangaDetails{SourceID: "0", URL: path, Title: filepath.Base(path), Initialized: true}, ctx.Err()
}
func (l *Local) ChapterList(ctx context.Context, path string) ([]ChapterInfo, error) {
	root, e := os.OpenRoot(l.root)
	if e != nil {
		return nil, e
	}
	defer root.Close()
	files, e := fs.ReadDir(root.FS(), path)
	if e != nil {
		return nil, e
	}
	list := []ChapterInfo{}
	for _, f := range files {
		if e = ctx.Err(); e != nil {
			return nil, e
		}
		if f.Type().IsRegular() && strings.EqualFold(filepath.Ext(f.Name()), ".cbz") {
			name := strings.TrimSuffix(f.Name(), filepath.Ext(f.Name()))
			num, _ := strconv.ParseFloat(name, 64)
			list = append(list, ChapterInfo{URL: filepath.Join(path, f.Name()), Name: name, Number: num})
		}
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Number != list[j].Number {
			return list[i].Number < list[j].Number
		}
		return list[i].Name < list[j].Name
	})
	for i := range list {
		list[i].Order = i + 1
	}
	return list, nil
}
func (l *Local) PageList(ctx context.Context, path string) ([]PageInfo, error) {
	n, e := cbz.Count(l.root, path)
	if e != nil {
		return nil, e
	}
	pages := make([]PageInfo, n)
	for i := range pages {
		pages[i] = PageInfo{ImageURL: "local:" + url.PathEscape(path), Meta: map[string]string{"index": strconv.Itoa(i)}}
	}
	return pages, ctx.Err()
}
func (l *Local) FetchImage(ctx context.Context, p PageInfo) ([]byte, string, error) {
	if e := ctx.Err(); e != nil {
		return nil, "", e
	}
	raw, ok := strings.CutPrefix(p.ImageURL, "local:")
	if !ok {
		return nil, "", fs.ErrInvalid
	}
	path, e := url.PathUnescape(raw)
	if e != nil {
		return nil, "", e
	}
	i, e := strconv.Atoi(p.Meta["index"])
	if e != nil {
		return nil, "", e
	}
	return cbz.Read(l.root, path, i)
}
