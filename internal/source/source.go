package source

import (
	"context"
	"errors"
	"sort"
	"suwayomi-go/internal/db"
	"sync"
)

var ErrUnavailable = errors.New("Source adapter is unavailable")

type PrefField struct {
	Key, Label, Kind string
	Secret           bool
	Default          string
	Options          []PrefOption
}
type PrefOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}
type MangaDetails = db.Manga
type ChapterInfo = db.Chapter
type PageInfo = db.Page
type MangaPage struct {
	Mangas      []MangaDetails
	HasNextPage bool
}

type Source interface {
	ID() string
	Name() string
	DisplayName() string
	Lang() string
	PkgName() string
	Version() string
	SupportsLatest() bool
	IsNsfw() bool
	IsConfigurable() bool
	PrefSchema() []PrefField
	Popular(context.Context, int) (*MangaPage, error)
	Latest(context.Context, int) (*MangaPage, error)
	Search(context.Context, int, string) (*MangaPage, error)
	MangaDetails(context.Context, string) (*MangaDetails, error)
	ChapterList(context.Context, string) ([]ChapterInfo, error)
	PageList(context.Context, string) ([]PageInfo, error)
	FetchImage(context.Context, PageInfo) ([]byte, string, error)
}

type Registry struct {
	mu      sync.RWMutex
	sources map[string]Source
}

func NewRegistry() *Registry             { return &Registry{sources: map[string]Source{}} }
func (r *Registry) Register(s Source)    { r.mu.Lock(); defer r.mu.Unlock(); r.sources[s.ID()] = s }
func (r *Registry) Get(id string) Source { r.mu.RLock(); defer r.mu.RUnlock(); return r.sources[id] }
func (r *Registry) All() []Source {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Source, 0, len(r.sources))
	for _, s := range r.sources {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID() < out[j].ID() })
	return out
}

// Descriptor preserves the installed extension identities until their Go adapters are registered.
type Descriptor struct {
	SourceID, SourceName, Language, Package, Release string
	NSFW, Configurable                               bool
	Fields                                           []PrefField
}

func (d Descriptor) ID() string   { return d.SourceID }
func (d Descriptor) Name() string { return d.SourceName }
func (d Descriptor) DisplayName() string {
	if d.ID() == "0" {
		return d.Name()
	}
	if d.Language == "zh-Hant" {
		return d.Name() + " (ZH-HANT)"
	}
	return d.Name() + " (ZH)"
}
func (d Descriptor) Lang() string                                     { return d.Language }
func (d Descriptor) PkgName() string                                  { return d.Package }
func (d Descriptor) Version() string                                  { return d.Release }
func (d Descriptor) SupportsLatest() bool                             { return true }
func (d Descriptor) IsNsfw() bool                                     { return d.NSFW }
func (d Descriptor) IsConfigurable() bool                             { return d.Configurable }
func (d Descriptor) PrefSchema() []PrefField                          { return append([]PrefField(nil), d.Fields...) }
func (d Descriptor) Popular(context.Context, int) (*MangaPage, error) { return nil, ErrUnavailable }
func (d Descriptor) Latest(context.Context, int) (*MangaPage, error)  { return nil, ErrUnavailable }
func (d Descriptor) Search(context.Context, int, string) (*MangaPage, error) {
	return nil, ErrUnavailable
}
func (d Descriptor) MangaDetails(context.Context, string) (*MangaDetails, error) {
	return nil, ErrUnavailable
}
func (d Descriptor) ChapterList(context.Context, string) ([]ChapterInfo, error) {
	return nil, ErrUnavailable
}
func (d Descriptor) PageList(context.Context, string) ([]PageInfo, error) { return nil, ErrUnavailable }
func (d Descriptor) FetchImage(context.Context, PageInfo) ([]byte, string, error) {
	return nil, "", ErrUnavailable
}

func Builtins(r *Registry, downloads string) {
	for _, entry := range []struct {
		id, name, lang, module, version string
		nsfw, account                   bool
	}{
		{"4654438345013653772", "包子漫画Plus", "zh", "baozimanhuaplus", "1.6.7", false, false},
		{"7289707411592168382", "嗶哩漫畫", "zh", "bilimanga", "1.6.18", false, false},
		{"6696312508930833206", "拷贝漫画", "zh", "copymanga", "1.6.88", false, true},
		{"2853734405579058222", "Hanime1.me", "zh", "hanime1", "1.6.1", true, false},
		{"6286738698187452081", "禁漫天堂", "zh", "jinmantiantang", "1.6.66", true, true},
		{"7057750772596492765", "漫画柜", "zh", "manhuagui", "1.6.2", false, true},
		{"1506592945012434101", "漫蛙2Plus", "zh", "manwayuplus", "1.6.11", false, false},
		{"6492346234228542735", "NoyAcg", "zh-Hant", "noyacg", "1.6.8", true, true},
		{"5768337869316468367", "哔咔漫画", "zh", "picacomic", "1.6.15", true, true},
		{"3001986353", "vomic漫+", "zh", "vomicmh", "1.4.4", false, true},
	} {
		d := Descriptor{SourceID: entry.id, SourceName: entry.name, Language: entry.lang, Package: "eu.kanade.tachiyomi.extension.zh." + entry.module, Release: entry.version, NSFW: entry.nsfw, Configurable: entry.module != "hanime1"}
		if d.Configurable {
			d.Fields = []PrefField{{Key: "mirror", Label: "镜像地址", Kind: "url"}}
		}
		if entry.account && d.Configurable {
			d.Fields = append(d.Fields, PrefField{Key: "username", Label: "账号", Kind: "text"}, PrefField{Key: "password", Label: "密码", Kind: "password", Secret: true})
		}
		r.Register(d)
	}
	r.Register(NewLocal(downloads))
}
