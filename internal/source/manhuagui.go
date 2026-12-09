package source

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/PuerkitoBio/goquery"
)

type manhuagui struct{ native }

func (m *manhuagui) base() string {
	return strings.TrimRight(m.setting("mirror", "https://www.manhuagui.com"), "/")
}
func (m *manhuagui) listing(ctx context.Context, path string) (*MangaPage, error) {
	d, e := m.doc(ctx, m.base(), path)
	if e != nil {
		return nil, e
	}
	out := &MangaPage{HasNextPage: d.Find("span.current + a").Length() > 0}
	d.Find("ul#contList > li, div.book-result > ul > li").Each(func(_ int, s *goquery.Selection) {
		a := s.Find("div.book-detail dt a").First()
		if a.Length() == 0 {
			a = s.Find("a.bcover").First()
		}
		u, _ := a.Attr("href")
		title := first(a.AttrOr("title", ""), a.Text())
		img := s.Find("a.bcover img").First()
		if u != "" && title != "" {
			out.Mangas = append(out.Mangas, MangaDetails{URL: pathOnly(u), Title: title, Thumbnail: resolve(m.base(), first(img.AttrOr("src", ""), img.AttrOr("data-src", "")))})
		}
	})
	return out, nil
}
func (m *manhuagui) Popular(ctx context.Context, p int) (*MangaPage, error) {
	return m.listing(ctx, fmt.Sprintf("/list/view_p%d.html", p))
}
func (m *manhuagui) Latest(ctx context.Context, p int) (*MangaPage, error) {
	return m.listing(ctx, fmt.Sprintf("/list/update_p%d.html", p))
}
func (m *manhuagui) Search(ctx context.Context, p int, q string) (*MangaPage, error) {
	if q == "" {
		return m.listing(ctx, fmt.Sprintf("/list/index_p%d.html", p))
	}
	return m.listing(ctx, fmt.Sprintf("/s/%s_p%d.html", url.PathEscape(q), p))
}
func (m *manhuagui) MangaDetails(ctx context.Context, raw string) (*MangaDetails, error) {
	u := pathOnly(raw)
	d, e := m.doc(ctx, m.base(), u)
	if e != nil {
		return nil, e
	}
	a := MangaDetails{URL: u, Title: d.Find("div.book-title > h1").First().Text(), Description: d.Find("#intro-all").First().Text(), Thumbnail: resolve(m.base(), d.Find("p.hcover > img").First().AttrOr("src", ""))}
	d.Find(".detail-list span").Each(func(_ int, s *goquery.Selection) {
		text := s.Text()
		if strings.Contains(text, "漫画作者") || strings.Contains(text, "漫畫作者") {
			a.Author = strings.TrimSpace(s.Find("a").Text())
		}
		if strings.Contains(text, "漫画剧情") || strings.Contains(text, "漫畫劇情") {
			s.Find("a").Each(func(_ int, g *goquery.Selection) { a.Genres = append(a.Genres, g.Text()) })
		}
	})
	switch d.Find(".detail-list li.status > span > span").First().Text() {
	case "连载中", "連載中":
		a.Status = "ONGOING"
	case "已完结", "已完結":
		a.Status = "COMPLETED"
	}
	return withTitle(a)
}
func (m *manhuagui) ChapterList(ctx context.Context, raw string) ([]ChapterInfo, error) {
	d, e := m.doc(ctx, m.base(), pathOnly(raw))
	if e != nil {
		return nil, e
	}
	var list []ChapterInfo
	if m.setting("restricted_chapters", "") == "true" {
		if encoded := d.Find("#__VIEWSTATE").AttrOr("value", ""); encoded != "" {
			decoded, e := decodeLZ64(encoded)
			if e != nil {
				return nil, e
			}
			d.Find("#erroraudit_show").ReplaceWithHtml(decoded)
		}
	}
	d.Find("[id^=chapter-list-]").Each(func(_ int, s *goquery.Selection) {
		pages := s.Find("ul")
		for i := pages.Length() - 1; i >= 0; i-- {
			pages.Eq(i).Find("li > a.status0").Each(func(_ int, a *goquery.Selection) {
				u := pathOnly(a.AttrOr("href", ""))
				if u != "" {
					list = append(list, ChapterInfo{URL: u, Name: first(a.AttrOr("title", ""), a.Text())})
				}
			})
		}
	})
	return nonempty(chapterOrder(list), "Manhuagui chapters")
}

var mhgPacked = regexp.MustCompile(`(?s)\}\s*\(\s*'((?:\\.|[^'])*)'\s*,\s*(\d+)\s*,\s*\d+\s*,\s*'([A-Za-z0-9+/=\s]+)'\s*\[\s*['"](?:split|\\x73\\x70\\x6c\\x69\\x63)['"]\s*\]\s*\(\s*'(?:\||\\x7c)'\s*\)`)
var mhgWords = regexp.MustCompile(`[0-9A-Za-z]+`)
var mhgJSON = regexp.MustCompile(`(?s)\(\s*(\{.*?\})\s*\)\.preInit`)

func mhgUnpack(html string) (map[string]any, error) {
	match := mhgPacked.FindStringSubmatch(html)
	if match != nil {
		dict, e := decodeLZ64(match[3])
		if e != nil {
			return nil, e
		}
		words := strings.Split(dict, "|")
		base, _ := strconv.Atoi(match[2])
		if base < 2 || base > 62 {
			return nil, errors.New("invalid Manhuagui script radix")
		}
		html = mhgWords.ReplaceAllStringFunc(strings.ReplaceAll(match[1], `\'`, "-"), func(word string) string {
			index := 0
			for _, ch := range word {
				d := strings.IndexRune("0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ", ch)
				if d < 0 || d >= base || index >= len(words) {
					return word
				}
				index = index*base + d
			}
			if index < len(words) && words[index] != "" {
				return words[index]
			}
			return word
		})
	}
	if m := mhgJSON.FindStringSubmatch(html); m != nil {
		return decode([]byte(m[1]))
	}
	return nil, errors.New("Manhuagui reader script missing or unsupported")
}
func (m *manhuagui) PageList(ctx context.Context, raw string) ([]PageInfo, error) {
	u := resolve(m.base(), pathOnly(raw))
	b, _, e := m.http.Get(ctx, u, headers(m.base()+"/"), 8<<20)
	if e != nil {
		return nil, e
	}
	data, e := mhgUnpack(string(b))
	if e != nil {
		return nil, e
	}
	var out []PageInfo
	for _, f := range arr(data["files"]) {
		imagePath := str(data["path"]) + str(f) + args("e", str(obj(data["sl"])["e"]), "m", str(obj(data["sl"])["m"]))
		out = append(out, PageInfo{ImageURL: "https://i.hamreus.com" + imagePath, Headers: headers(u), Meta: map[string]string{"fallback": "https://cf.hamreus.com" + imagePath}})
	}
	return nonempty(out, "Manhuagui pages")
}
func (m *manhuagui) FetchImage(ctx context.Context, p PageInfo) ([]byte, string, error) {
	b, t, e := m.native.FetchImage(ctx, p)
	if e != nil && p.Meta["fallback"] != "" {
		p.ImageURL = p.Meta["fallback"]
		return m.native.FetchImage(ctx, p)
	}
	return b, t, e
}

func decodeLZ64(raw string) (string, error) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/="
	raw = strings.Join(strings.Fields(raw), "")
	position := 0
	read := func(n int) (int, bool) {
		out := 0
		for i := 0; i < n; i++ {
			if position >= len(raw)*6 {
				return 0, false
			}
			v := strings.IndexByte(alphabet, raw[position/6])
			if v < 0 {
				return 0, false
			}
			if v&(1<<(5-position%6)) != 0 {
				out |= 1 << i
			}
			position++
		}
		return out, true
	}
	fail := errors.New("invalid LZString stream")
	initial, ok := read(2)
	if !ok || initial == 3 {
		return "", fail
	}
	if initial == 2 {
		return "", nil
	}
	length := 8
	if initial == 1 {
		length = 16
	}
	first, ok := read(length)
	if !ok {
		return "", fail
	}
	dict := [][]uint16{nil, nil, nil, {uint16(first)}}
	previous := dict[3]
	result := append([]uint16{}, previous...)
	bits, remaining := 3, 4
	for len(result) < 8<<20 {
		code, ok := read(bits)
		if !ok {
			return "", fail
		}
		if code == 2 {
			return string(utf16.Decode(result)), nil
		}
		if code < 2 {
			length := 8
			if code == 1 {
				length = 16
			}
			value, ok := read(length)
			if !ok {
				return "", fail
			}
			code = len(dict)
			dict = append(dict, []uint16{uint16(value)})
			remaining--
		}
		if remaining == 0 {
			remaining = 1 << bits
			bits++
		}
		var entry []uint16
		switch {
		case code < len(dict) && len(dict[code]) > 0:
			entry = dict[code]
		case code == len(dict):
			entry = append(append([]uint16{}, previous...), previous[0])
		default:
			return "", fail
		}
		result = append(result, entry...)
		dict = append(dict, append(append([]uint16{}, previous...), entry[0]))
		remaining--
		previous = entry
		if remaining == 0 {
			remaining = 1 << bits
			bits++
		}
	}
	return "", errors.New("LZString output exceeds limit")
}
