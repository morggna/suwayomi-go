package source

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

type bili struct{ native }

func (b *bili) base() string { return b.setting("mirror", "https://www.bilimanga.net") }

var biliID = regexp.MustCompile(`^/detail/(\d+)\.html$`)
var biliPagination = regexp.MustCompile(`第(\d+)/(\d+)页`)

func (b *bili) listing(ctx context.Context, route string) (*MangaPage, error) {
	doc, err := b.doc(ctx, b.base(), route)
	if err != nil {
		return nil, err
	}
	if doc.Find(".aui-ver-form").Length() > 0 {
		return nil, errors.New("BiliManga search requires site verification")
	}
	out := &MangaPage{}
	doc.Find("a.book-layout").Each(func(_ int, row *goquery.Selection) {
		image := row.Find("img").First()
		link := pathOnly(row.AttrOr("href", ""))
		title := image.AttrOr("alt", "")
		if biliID.MatchString(link) && title != "" {
			out.Mangas = append(out.Mangas, MangaDetails{URL: link, Title: title, Thumbnail: resolve(b.base(), image.AttrOr("data-src", ""))})
		}
	})
	if m := biliPagination.FindStringSubmatch(doc.Find("#pagelink > span").Text()); m != nil {
		current, _ := strconv.Atoi(m[1])
		last, _ := strconv.Atoi(m[2])
		out.HasNextPage = current < last
	} else {
		out.HasNextPage = len(out.Mangas) == 50
	}
	return out, nil
}
func (b *bili) Popular(ctx context.Context, p int) (*MangaPage, error) {
	return b.listing(ctx, fmt.Sprintf("/top/weekvisit/%d.html", p))
}
func (b *bili) Latest(ctx context.Context, p int) (*MangaPage, error) {
	return b.listing(ctx, fmt.Sprintf("/top/lastupdate/%d.html", p))
}
func (b *bili) Search(ctx context.Context, p int, q string) (*MangaPage, error) {
	if strings.TrimSpace(q) == "" {
		return b.Popular(ctx, p)
	}
	return b.listing(ctx, fmt.Sprintf("/search/%s_%d.html", url.PathEscape(q), p))
}
func (b *bili) MangaDetails(ctx context.Context, raw string) (*MangaDetails, error) {
	route := pathOnly(raw)
	if !biliID.MatchString(route) {
		return nil, errors.New("invalid BiliManga title path")
	}
	d, e := b.doc(ctx, b.base(), route)
	if e != nil {
		return nil, e
	}
	m := MangaDetails{URL: route, Title: d.Find(".book-title").First().Text(), Description: strings.TrimSpace(d.Find("#bookSummary > content").Text()), Thumbnail: resolve(b.base(), d.Find(".book-cover").AttrOr("src", "")), Artist: d.Find(".authorname").Text()}
	m.Author = first(d.Find(".illname").Text(), m.Artist)
	d.Find(".tag-small").Each(func(_ int, s *goquery.Selection) { m.Genres = append(m.Genres, s.Text()) })
	return withTitle(m)
}
func (b *bili) ChapterList(ctx context.Context, raw string) ([]ChapterInfo, error) {
	m := biliID.FindStringSubmatch(pathOnly(raw))
	if m == nil {
		return nil, errors.New("invalid BiliManga title path")
	}
	d, e := b.doc(ctx, b.base(), "/read/"+m[1]+"/catalog")
	if e != nil {
		return nil, e
	}
	var list []ChapterInfo
	groups := d.Find(".catalog-volume")
	if groups.Length() == 0 {
		groups = d.Selection
	}
	groups.Each(func(_ int, group *goquery.Selection) {
		links := group.Find(".chapter-li-a")
		volume := strings.TrimSpace(strings.TrimPrefix(group.Find(".chapter-bar").First().Text(), d.Find(".book-title").First().Text()))
		links.Each(func(index int, a *goquery.Selection) {
			route := pathOnly(a.AttrOr("href", ""))
			if !strings.HasPrefix(route, "/") {
				switch {
				case index > 0:
					route = pathOnly(links.Eq(index-1).AttrOr("href", "")) + "#next"
				case links.Length() > 1:
					route = pathOnly(links.Eq(1).AttrOr("href", "")) + "#prev"
				default:
					return
				}
			}
			if strings.HasPrefix(route, "/") {
				list = append(list, ChapterInfo{URL: route, Name: strings.TrimSpace(a.Text()), Scanlator: volume})
			}
		})
	})
	for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 {
		list[i], list[j] = list[j], list[i]
	}
	return nonempty(chapterOrder(list), "BiliManga chapters")
}
func (b *bili) PageList(ctx context.Context, raw string) ([]PageInfo, error) {
	route, neighbour, _ := strings.Cut(raw, "#")
	route = pathOnly(route)
	d, e := b.doc(ctx, b.base(), route)
	if e != nil {
		return nil, e
	}
	if neighbour == "next" || neighbour == "prev" {
		link := d.Find("a[rel='"+neighbour+"'], a#"+neighbour+", a#"+neighbour+"Link").First().AttrOr("href", "")
		if !strings.HasPrefix(pathOnly(link), "/") {
			return nil, errors.New("BiliManga neighbouring chapter unavailable")
		}
		return b.PageList(ctx, pathOnly(link))
	}
	var out []PageInfo
	d.Find("#acontentz img.imagecontent").Each(func(_ int, s *goquery.Selection) {
		if u := s.AttrOr("data-src", ""); u != "" {
			out = append(out, PageInfo{ImageURL: resolve(b.base(), u), Headers: headers(resolve(b.base(), route))})
		}
	})
	return nonempty(out, "BiliManga pages")
}

type hanime struct{ native }

func (h *hanime) base() string { return h.setting("mirror", "https://hanimeone.me") }
func srcset(raw string) string {
	value, _, _ := strings.Cut(raw, ",")
	fields := strings.Fields(value)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}
func (h *hanime) listing(ctx context.Context, route, section string) (*MangaPage, error) {
	d, e := h.doc(ctx, h.base(), route)
	if e != nil {
		return nil, e
	}
	out := &MangaPage{HasNextPage: d.Find("ul.pagination a[rel=next]").Length() > 0}
	cards := d.Find("#comics-search-tag-top-row + div .comic-rows-videos-div")
	if section != "" {
		cards = d.Find("h3").FilterFunction(func(_ int, s *goquery.Selection) bool { return strings.Contains(s.Text(), section) }).NextAllFiltered("div.comic-rows-videos-div")
	}
	cards.Each(func(_ int, s *goquery.Selection) {
		u := pathOnly(s.Find("a").First().AttrOr("href", ""))
		title := strings.TrimSpace(s.Find(".comic-rows-videos-title").Text())
		if u != "" && title != "" {
			out.Mangas = append(out.Mangas, MangaDetails{URL: u, Title: title, Thumbnail: resolve(h.base(), srcset(s.Find("img").AttrOr("data-srcset", "")))})
		}
	})
	return out, nil
}
func (h *hanime) Popular(ctx context.Context, p int) (*MangaPage, error) {
	out, e := h.listing(ctx, "/comics", "發燒漫畫")
	if out != nil {
		out.HasNextPage = false
	}
	return out, e
}
func (h *hanime) Latest(ctx context.Context, p int) (*MangaPage, error) {
	return h.listing(ctx, "/comics"+args("page", strconv.Itoa(p)), "最新上傳")
}
func (h *hanime) Search(ctx context.Context, p int, q string) (*MangaPage, error) {
	return h.listing(ctx, "/comics/search"+args("query", q, "page", strconv.Itoa(p)), "")
}
func (h *hanime) MangaDetails(ctx context.Context, raw string) (*MangaDetails, error) {
	route := pathOnly(raw)
	d, e := h.doc(ctx, h.base(), route)
	if e != nil {
		return nil, e
	}
	title := d.Find("h3.title.comics-metadata-top-row").First()
	m := MangaDetails{URL: route, Title: strings.TrimSpace(title.Text()), Thumbnail: resolve(h.base(), srcset(title.Parent().Parent().Find("div.col-md-4 img").AttrOr("data-srcset", "")))}
	title.Parent().Find("div.no-select").Each(func(_ int, s *goquery.Selection) {
		label := s.Parent().Text()
		if strings.Contains(label, "作者：") || strings.Contains(label, "社團：") {
			m.Author = first(m.Author, strings.TrimSpace(s.Text()))
		}
		if strings.Contains(label, "分類：") {
			m.Genres = append(m.Genres, strings.TrimSpace(s.Text()))
		}
	})
	return withTitle(m)
}
func (h *hanime) ChapterList(ctx context.Context, raw string) ([]ChapterInfo, error) {
	route := pathOnly(raw)
	d, e := h.doc(ctx, h.base(), route)
	if e != nil {
		return nil, e
	}
	var list []ChapterInfo
	d.Find("h3").FilterFunction(func(_ int, s *goquery.Selection) bool { return strings.Contains(s.Text(), "相關集數列表") }).NextAllFiltered("div.comic-rows-videos-div").Each(func(_ int, s *goquery.Selection) {
		u := pathOnly(s.Find("a").AttrOr("href", ""))
		if u == "" {
			return
		}
		label := "關聯："
		if u == route {
			label = "當前："
		}
		list = append(list, ChapterInfo{URL: strings.TrimRight(u, "/") + "/1", Name: label + s.Find(".comic-rows-videos-title").Text()})
	})
	if len(list) == 0 {
		list = append(list, ChapterInfo{URL: strings.TrimRight(route, "/") + "/1", Name: "單章節"})
	}
	return chapterOrder(list), nil
}
func (h *hanime) PageList(ctx context.Context, raw string) ([]PageInfo, error) {
	route := pathOnly(raw)
	d, e := h.doc(ctx, h.base(), route)
	if e != nil {
		return nil, e
	}
	image := d.Find("img#current-page-image")
	prefix := image.AttrOr("data-prefix", "")
	ext := image.AttrOr("data-extension", "")
	count, _ := strconv.Atoi(d.Find(".comic-show-content-nav").AttrOr("data-pages", ""))
	if count < 1 || count > 20000 || prefix == "" || ext == "" {
		return nil, errors.New("Hanime1 reader data unavailable")
	}
	gallery := path.Dir(route)
	d, e = h.doc(ctx, h.base(), gallery)
	if e != nil {
		return nil, e
	}
	extensions := map[string]string{}
	d.Find("a[href] img[data-srcset]").Each(func(_ int, s *goquery.Selection) {
		u := pathOnly(s.Parent().AttrOr("href", ""))
		if path.Dir(u) == gallery {
			if x := path.Ext(pathOnly(srcset(s.AttrOr("data-srcset", "")))); x != "" {
				extensions[path.Base(u)] = strings.TrimPrefix(x, ".")
			}
		}
	})
	out := make([]PageInfo, count)
	for i := range out {
		n := strconv.Itoa(i + 1)
		out[i] = PageInfo{ImageURL: resolve(h.base(), prefix+n+"."+first(extensions[n], ext)), Headers: headers(resolve(h.base(), route))}
	}
	return out, nil
}
