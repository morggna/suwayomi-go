package source

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

type copyManga struct{ native }

func (c *copyManga) base() string {
	return strings.TrimRight(c.setting("mirror", "https://api.manga2025.com"), "/")
}

func (c *copyManga) hotmanga() bool {
	host, _ := url.Parse(c.base())
	return c.setting("hotmanga", "") == "true" || host != nil && (host.Hostname() == "api.manga2025.com" || strings.Contains(host.Hostname(), "hotmanga"))
}

func (c *copyManga) PrefSchema() []PrefField {
	fields := c.native.PrefSchema()
	return append(fields, PrefField{Key: "platform", Label: "平台标识（留空自动）", Kind: "text"}, PrefField{Key: "response_key", Label: "旧版响应解密密钥", Kind: "password", Secret: true}, PrefField{Key: "session_token", Label: "会话令牌", Kind: "password", Secret: true})
}
func (c *copyManga) api(ctx context.Context, route string) (map[string]any, error) {
	origin, version := "https://2025copy.com", "2026.08.21"
	if c.hotmanga() {
		origin, version = "https://m.relamanhua.org", "2025.11.21"
	}
	h := headers(origin + "/")
	for k, v := range map[string]string{"Accept": "application/json", "Accept-Language": "en-US,en;q=0.9,zh-TW;q=0.8,zh;q=0.7", "Origin": "https://2025copy.com", "Version": "2026.08.21", "Region": "0", "Webp": "1"} {
		h[k] = v
	}
	h["Origin"], h["Version"] = origin, version
	if c.hotmanga() {
		delete(h, "Region")
	}
	if platform := c.setting("platform", ""); platform != "" {
		h["platform"] = platform
	}
	if token := c.setting("session_token", ""); token != "" {
		h["Authorization"] = "Token " + token
	}
	b, _, e := c.http.Get(ctx, c.base()+"/api/v3"+route, h, 12<<20)
	if e != nil {
		return nil, e
	}
	m, e := decode(b)
	if e != nil {
		return nil, e
	}
	if code := num(m["code"]); code != 0 && code != 200 {
		return nil, CopyAPIError(code)
	}
	result := val(m, "results", "data")
	if o := obj(result); o != nil {
		return o, nil
	}
	if encrypted := str(result); encrypted != "" {
		key := c.setting("response_key", "")
		if key == "" {
			return nil, errors.New("CopyManga encrypted response requires response_key")
		}
		return copyDecrypt(encrypted, key)
	}
	return nil, errors.New("CopyManga response has no results")
}

type CopyAPIError int

func (e CopyAPIError) Error() string { return fmt.Sprintf("CopyManga API code %d", int(e)) }
func copyDecrypt(raw, key string) (map[string]any, error) {
	if len(raw) < 32 {
		return nil, errors.New("invalid CopyManga encrypted response")
	}
	block, e := aes.NewCipher([]byte(key))
	if e != nil {
		return nil, errors.New("invalid CopyManga response key")
	}
	data, e := hex.DecodeString(raw[16:])
	if e != nil || len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, errors.New("invalid CopyManga encrypted response")
	}
	cipher.NewCBCDecrypter(block, []byte(raw[:16])).CryptBlocks(data, data)
	n := int(data[len(data)-1])
	if n < 1 || n > aes.BlockSize {
		return nil, errors.New("invalid CopyManga response padding")
	}
	for _, v := range data[len(data)-n:] {
		if int(v) != n {
			return nil, errors.New("invalid CopyManga response padding")
		}
	}
	return decode(data[:len(data)-n])
}
func copyTitle(m map[string]any) MangaDetails {
	status := "UNKNOWN"
	switch num(obj(m["status"])["value"]) {
	case 0:
		status = "ONGOING"
	case 1:
		status = "COMPLETED"
	}
	return MangaDetails{URL: "/comic/" + str(m["path_word"]), Title: str(m["name"]), Thumbnail: str(m["cover"]), Description: str(m["brief"]), Author: strings.Join(texts(m["author"]), ", "), Genres: texts(m["theme"]), Status: status}
}
func (c *copyManga) listing(ctx context.Context, route string, page int) (*MangaPage, error) {
	m, e := c.api(ctx, route)
	if e != nil {
		return nil, e
	}
	items := arr(m["list"])
	out := &MangaPage{HasNextPage: page*21 < num(m["total"])}
	for _, item := range items {
		v := obj(item)
		if inner := obj(v["comic"]); inner != nil {
			v = inner
		}
		a := copyTitle(v)
		if a.Title != "" && a.URL != "/comic/" {
			out.Mangas = append(out.Mangas, a)
		}
	}
	return out, nil
}
func copyOffset(page int) string { return strconv.Itoa((page - 1) * 21) }
func (c *copyManga) Popular(ctx context.Context, p int) (*MangaPage, error) {
	return c.listing(ctx, "/ranks"+args("type", "1", "limit", "21", "offset", copyOffset(p), "date_type", "day"), p)
}
func (c *copyManga) Latest(ctx context.Context, p int) (*MangaPage, error) {
	if c.hotmanga() {
		return c.listing(ctx, "/comics"+args("limit", "21", "offset", copyOffset(p), "ordering", "-datetime_updated"), p)
	}
	return c.listing(ctx, "/update/newest"+args("limit", "21", "offset", copyOffset(p)), p)
}
func (c *copyManga) Search(ctx context.Context, p int, q string) (*MangaPage, error) {
	return c.listing(ctx, "/search/comic"+args("limit", "21", "offset", copyOffset(p), "q", q, "q_type", ""), p)
}
func copySlug(raw string) string {
	p := segments(raw)
	if len(p) > 1 && p[0] == "comic" {
		return url.PathEscape(p[1])
	}
	return ""
}
func (c *copyManga) detail(ctx context.Context, raw string) (map[string]any, error) {
	slug := copySlug(raw)
	if slug == "" {
		return nil, errors.New("invalid CopyManga URL")
	}
	return c.api(ctx, "/comic2/"+slug)
}
func (c *copyManga) MangaDetails(ctx context.Context, raw string) (*MangaDetails, error) {
	m, e := c.detail(ctx, raw)
	if e != nil {
		return nil, e
	}
	return withTitle(copyTitle(obj(m["comic"])))
}
func (c *copyManga) ChapterList(ctx context.Context, raw string) ([]ChapterInfo, error) {
	m, e := c.detail(ctx, raw)
	if e != nil {
		return nil, e
	}
	groups := obj(m["groups"])
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	slug := copySlug(raw)
	var list []ChapterInfo
	for _, k := range keys {
		group := obj(groups[k])
		name := first(str(group["name"]), k)
		id := first(str(group["path_word"]), k)
		for offset := 0; offset < 20000; {
			data, e := c.api(ctx, "/comic/"+slug+"/group/"+url.PathEscape(id)+"/chapters"+args("limit", "100", "offset", strconv.Itoa(offset), "_update", "true"))
			if e != nil {
				return nil, e
			}
			items := arr(data["list"])
			for _, item := range items {
				chapter := obj(item)
				uuid := str(chapter["uuid"])
				if uuid == "" {
					continue
				}
				ch := ChapterInfo{URL: slug + "/chapter/" + uuid, Name: str(chapter["name"]), Scanlator: name}
				if parsed, e := time.ParseInLocation("2006-01-02 15:04:05", str(chapter["datetime_created"]), time.FixedZone("CST", 8*3600)); e == nil {
					ch.Uploaded = parsed.UnixMilli()
				}
				list = append(list, ch)
			}
			offset += len(items)
			if len(items) == 0 || offset >= num(data["total"]) {
				break
			}
		}
	}
	return nonempty(chapterOrder(list), "CopyManga chapters")
}
func (c *copyManga) PageList(ctx context.Context, raw string) ([]PageInfo, error) {
	path := strings.TrimPrefix(pathOnly(raw), "/comic/")
	path = strings.Trim(path, "/")
	parts := strings.Split(path, "/")
	if len(parts) != 3 || parts[1] != "chapter" && parts[1] != "chapter2" {
		return nil, errors.New("invalid CopyManga chapter URL")
	}
	route := "chapter2"
	if c.hotmanga() {
		route = "chapter"
	}
	m, e := c.api(ctx, "/comic/"+url.PathEscape(parts[0])+"/"+route+"/"+url.PathEscape(parts[2]))
	if e != nil {
		return nil, e
	}
	chapter := obj(m["chapter"])
	list := arr(chapter["contents"])
	order := arr(chapter["words"])
	type rankedPage struct {
		p    PageInfo
		rank int
	}
	var ranked []rankedPage
	for i, v := range list {
		image := str(obj(v)["url"])
		if image == "" {
			continue
		}
		rank := i
		if len(order) == len(list) {
			rank = num(order[i])
		}
		ranked = append(ranked, rankedPage{PageInfo{ImageURL: image, Headers: headers("https://2025copy.com/")}, rank})
	}
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].rank < ranked[j].rank })
	out := make([]PageInfo, 0, len(ranked))
	for _, v := range ranked {
		out = append(out, v.p)
	}
	return nonempty(out, "CopyManga pages")
}
