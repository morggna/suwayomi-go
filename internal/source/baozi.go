package source

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

type baozi struct{ native }

func (b *baozi) base() string {
	return strings.TrimRight(b.setting("mirror", "https://tw.webmota.com"), "/")
}

func (b *baozi) Popular(ctx context.Context, page int) (*MangaPage, error) {
	u := b.base() + "/api/bzmhq/amp_comic_list" + args("type", "all", "region", "all", "state", "all", "filter", "*", "page", strconv.Itoa(page))
	body, _, err := b.http.Get(ctx, u, headers(b.base()+"/"), 8<<20)
	if err != nil {
		return nil, err
	}
	data, err := decode(body)
	if err != nil {
		return nil, err
	}
	if wrapped := obj(data["data"]); wrapped != nil {
		data = wrapped
	}
	result := &MangaPage{HasNextPage: str(data["next"]) != ""}
	for _, item := range arr(data["items"]) {
		v := obj(item)
		id := str(val(v, "comic_id", "comicId"))
		if id == "" {
			continue
		}
		result.Mangas = append(result.Mangas, MangaDetails{URL: "/comic/" + id, Title: str(v["name"]), Author: str(v["author"]), Thumbnail: resolve(b.base(), str(val(v, "topic_img", "topicImg"))), Genres: texts(val(v, "type_names", "typeNames"))})
	}
	return result, nil
}

func (b *baozi) Latest(ctx context.Context, page int) (*MangaPage, error) {
	return b.htmlList(ctx, "/list/new"+args("page", strconv.Itoa(page)))
}

func (b *baozi) Search(ctx context.Context, page int, query string) (*MangaPage, error) {
	return b.htmlList(ctx, "/search"+args("q", query, "page", strconv.Itoa(page)))
}

func (b *baozi) htmlList(ctx context.Context, path string) (*MangaPage, error) {
	doc, err := b.doc(ctx, b.base(), path)
	if err != nil {
		return nil, err
	}
	result := &MangaPage{HasNextPage: doc.Find("a[rel=next]").Length() > 0}
	seen := map[string]bool{}
	doc.Find("a.comics-card__poster, a.comics-card__info").Each(func(_ int, s *goquery.Selection) {
		u := pathOnly(s.AttrOr("href", ""))
		if !strings.HasPrefix(u, "/comic/") || strings.HasPrefix(u, "/comic/chapter/") || seen[u] {
			return
		}
		card := s.Closest(".comics-card")
		image := s.Find("amp-img,img").First()
		if image.Length() == 0 {
			image = card.Find("amp-img,img").First()
		}
		title := first(strings.TrimSpace(card.Find(".comics-card__title h3, .comics-card__title").First().Text()), s.AttrOr("title", ""), image.AttrOr("alt", ""), strings.TrimSpace(s.Text()))
		if title == "" {
			return
		}
		seen[u] = true
		result.Mangas = append(result.Mangas, MangaDetails{URL: u, Title: title, Thumbnail: resolve(b.base(), first(image.AttrOr("src", ""), image.AttrOr("data-src", "")))})
	})
	return result, nil
}

func (b *baozi) MangaDetails(ctx context.Context, raw string) (*MangaDetails, error) {
	u := pathOnly(raw)
	doc, err := b.doc(ctx, b.base(), u)
	if err != nil {
		return nil, err
	}
	manga := MangaDetails{URL: u, Title: doc.Find("h1.comics-detail__title").First().Text(), Author: doc.Find("h2.comics-detail__author").First().Text(), Description: doc.Find("p.comics-detail__desc").First().Text(), Thumbnail: resolve(b.base(), doc.Find("div.pure-g div > amp-img").First().AttrOr("src", ""))}
	doc.Find("div.tag-list span.tag").Each(func(_ int, s *goquery.Selection) { manga.Genres = append(manga.Genres, s.Text()) })
	return withTitle(manga)
}

var baoziEpisode = regexp.MustCompile(`/(\d+)_(\d+)\.html$`)

func (b *baozi) ChapterList(ctx context.Context, raw string) ([]ChapterInfo, error) {
	doc, err := b.doc(ctx, b.base(), pathOnly(raw))
	if err != nil {
		return nil, err
	}
	var list []ChapterInfo
	seen := map[string]bool{}
	doc.Find(".comics-chapters a[href], #chapter-items a[href]").Each(func(_ int, s *goquery.Selection) {
		u := baoziChapterPath(s.AttrOr("href", ""))
		id := baoziEpisode.FindStringSubmatch(u)
		if len(id) != 3 || seen[u] {
			return
		}
		seen[u] = true
		order, _ := strconv.Atoi(id[2])
		list = append(list, ChapterInfo{URL: u, Name: strings.TrimSpace(s.Text()), Number: float64(order)})
	})
	sort.SliceStable(list, func(i, j int) bool { return list[i].Number > list[j].Number })
	return nonempty(chapterOrder(list), "Baozi chapters")
}

func baoziChapterPath(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if u.Path != "/user/page_direct" {
		return u.Path
	}
	q := u.Query()
	comic, section, chapter := q.Get("comic_id"), q.Get("section_slot"), q.Get("chapter_slot")
	if comic == "" || strings.ContainsAny(comic, "/\\") {
		return ""
	}
	if _, err := strconv.Atoi(section); err != nil {
		return ""
	}
	if _, err := strconv.Atoi(chapter); err != nil {
		return ""
	}
	return "/comic/chapter/" + comic + "/" + section + "_" + chapter + ".html"
}

func (b *baozi) PageList(ctx context.Context, raw string) ([]PageInfo, error) {
	u := pathOnly(raw)
	doc, err := b.doc(ctx, b.base(), u)
	if err != nil {
		return nil, err
	}
	var list []PageInfo
	seen := map[string]bool{}
	add := func(raw string) {
		if raw == "" || seen[raw] {
			return
		}
		seen[raw] = true
		list = append(list, PageInfo{ImageURL: resolve(b.base(), raw), Headers: headers(resolve(b.base(), u))})
	}
	doc.Find("div.chapter-img img.comic-contain__item[data-src], amp-img.comic-contain__item").Each(func(_ int, s *goquery.Selection) { add(first(s.AttrOr("data-src", ""), s.AttrOr("src", ""))) })
	if len(list) == 0 {
		doc.Find("amp-state[id^=chapter][id$=Src] > script[type='application/json']").Each(func(_ int, s *goquery.Selection) {
			var value any
			if json.Unmarshal([]byte(s.Text()), &value) == nil {
				for _, url := range baoziImageURLs(value) {
					add(url)
				}
			}
		})
	}
	return nonempty(list, "Baozi pages")
}

func baoziImageURLs(value any) []string {
	switch v := value.(type) {
	case string:
		if strings.HasPrefix(v, "/") || strings.HasPrefix(v, "https://") || strings.HasPrefix(v, "http://") {
			return []string{v}
		}
	case []any:
		var out []string
		for _, item := range v {
			out = append(out, baoziImageURLs(item)...)
		}
		return out
	case map[string]any:
		for _, key := range []string{"src", "img", "images", "urls", "url"} {
			if result := baoziImageURLs(v[key]); len(result) > 0 {
				return result
			}
		}
	}
	return nil
}

func (b *baozi) FetchImage(ctx context.Context, page PageInfo) ([]byte, string, error) {
	if cdn := b.setting("image_origin", ""); cdn != "" {
		candidate := page
		candidate.ImageURL = resolve(cdn, pathOnly(page.ImageURL))
		if data, kind, err := b.native.FetchImage(ctx, candidate); err == nil {
			return data, kind, nil
		}
	}
	data, kind, err := b.native.FetchImage(ctx, page)
	if err != nil {
		return nil, "", fmt.Errorf("Baozi image fetch: %w", err)
	}
	return data, kind, nil
}
