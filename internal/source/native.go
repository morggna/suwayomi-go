package source

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

type native struct {
	Descriptor
	http  *HTTPClient
	prefs func(string) map[string]string
}

func (n native) setting(key, fallback string) string {
	if n.prefs != nil {
		if v := n.prefs(n.ID())[key]; v != "" {
			return v
		}
	}
	return fallback
}
func (n native) PrefSchema() []PrefField { return localizedPrefs(n.Descriptor) }
func resolve(base, path string) string {
	b, e := url.Parse(base)
	if e != nil {
		return ""
	}
	p, e := url.Parse(path)
	if e != nil {
		return ""
	}
	return b.ResolveReference(p).String()
}
func pathOnly(raw string) string {
	u, e := url.Parse(raw)
	if e != nil {
		return ""
	}
	return u.Path
}
func segments(path string) []string { return strings.Split(strings.Trim(pathOnly(path), "/"), "/") }
func args(kv ...string) string {
	v := url.Values{}
	for i := 0; i < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	return "?" + v.Encode()
}
func first(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
func str(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return ""
}
func num(v any) int            { i, _ := strconv.Atoi(str(v)); return i }
func obj(v any) map[string]any { m, _ := v.(map[string]any); return m }
func arr(v any) []any          { a, _ := v.([]any); return a }
func texts(v any) []string {
	if s := str(v); s != "" {
		return []string{s}
	}
	var out []string
	for _, x := range arr(v) {
		if s := first(str(x), str(obj(x)["name"]), str(obj(x)["title"])); s != "" {
			out = append(out, s)
		}
	}
	return out
}
func val(m map[string]any, keys ...string) any {
	for _, k := range keys {
		if m[k] != nil {
			return m[k]
		}
	}
	return nil
}
func decode(body []byte) (map[string]any, error) {
	var m map[string]any
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	if d.Decode(&m) != nil || m == nil {
		return nil, errors.New("unexpected upstream JSON")
	}
	return m, nil
}
func headers(referer string) map[string]string {
	return map[string]string{"User-Agent": "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36", "Referer": referer}
}
func (n native) doc(ctx context.Context, base, path string) (*goquery.Document, error) {
	b, _, e := n.http.Get(ctx, resolve(base, path), headers(base+"/"), 8<<20)
	if e != nil {
		return nil, e
	}
	return goquery.NewDocumentFromReader(bytes.NewReader(b))
}
func (n native) FetchImage(ctx context.Context, p PageInfo) ([]byte, string, error) {
	return n.http.FetchImage(ctx, p)
}
func chapterOrder(list []ChapterInfo) []ChapterInfo {
	for i := range list {
		list[i].Order = len(list) - i
	}
	return list
}
func withTitle(m MangaDetails) (*MangaDetails, error) {
	if m.Title == "" {
		return nil, errors.New("title absent from upstream response")
	}
	m.Initialized = true
	return &m, nil
}
func nonempty[T any](list []T, what string) ([]T, error) {
	if len(list) == 0 {
		return nil, fmt.Errorf("upstream returned no %s", what)
	}
	return list, nil
}

// RegisterNative replaces the descriptors with native adapters. Each source owns its session.
func RegisterNative(registry *Registry, proxy string, prefs func(string) map[string]string) error {
	for _, id := range []string{"6492346234228542735", "6286738698187452081", "5768337869316468367", "7057750772596492765", "4654438345013653772", "6696312508930833206", "7289707411592168382", "2853734405579058222", "1506592945012434101", "3001986353"} {
		descriptor, ok := registry.Get(id).(Descriptor)
		if !ok {
			return errors.New("native source descriptor missing")
		}
		client, e := NewHTTPClient(proxy)
		if e != nil {
			return e
		}
		n := native{descriptor, client, prefs}
		switch id {
		case "6492346234228542735":
			registry.Register(&noy{native: n})
		case "6286738698187452081":
			registry.Register(&jm{n})
		case "5768337869316468367":
			registry.Register(&pica{native: n})
		case "7057750772596492765":
			registry.Register(&manhuagui{n})
		case "4654438345013653772":
			registry.Register(&baozi{n})
		case "6696312508930833206":
			registry.Register(&copyManga{n})
		case "7289707411592168382":
			registry.Register(&bili{n})
		case "2853734405579058222":
			registry.Register(&hanime{n})
		case "1506592945012434101":
			registry.Register(&manwa{native: n})
		case "3001986353":
			registry.Register(&vomic{n})
		}
	}
	return nil
}
