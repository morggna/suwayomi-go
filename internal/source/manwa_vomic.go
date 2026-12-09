package source

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"suwayomi-go/internal/cbz"
)

type manwa struct {
	native
	keyMu    sync.Mutex
	imageKey string
}

func (m *manwa) PrefSchema() []PrefField {
	return append(m.native.PrefSchema(), choice("image_origin", "图床线路", "select_or_custom", "", PrefOption{"", "自动"}, PrefOption{"https://tu.mwzu.cc", "高速"}, PrefOption{"https://svip.mwtt.cc", "稳定"}, PrefOption{"https://fm.mwtt.cc", "备用一"}, PrefOption{"https://mg.mwre.cc", "备用二"}), PrefField{Key: "image_key", Label: "图片解密密钥", Kind: "password", Secret: true})
}

var manwaKeyPattern = regexp.MustCompile(`AES_KEY\s*:\s*['"]([^'"]+)['"]`)

func (m *manwa) FetchImage(ctx context.Context, page PageInfo) ([]byte, string, error) {
	b, kind, err := m.native.FetchImage(ctx, page)
	if err != nil {
		return nil, "", err
	}
	if ct := cbz.ContentType(b); ct != "" {
		return b, ct, nil
	}
	if strings.HasPrefix(kind, "text/") {
		return nil, "", errors.New("Manwa image origin returned text")
	}
	if key := m.setting("image_key", ""); key != "" {
		if data, ct := manwaDecode(b, key); ct != "" {
			return data, ct, nil
		}
	}
	m.keyMu.Lock()
	defer m.keyMu.Unlock()
	if data, ct := manwaDecode(b, m.imageKey); ct != "" {
		return data, ct, nil
	}
	script, _, err := m.http.Get(ctx, m.base()+"/static/assets/js/base.js", headers(m.base()+"/"), 2<<20)
	if err != nil {
		return nil, "", err
	}
	match := manwaKeyPattern.FindSubmatch(script)
	if match == nil {
		return nil, "", errors.New("Manwa image key unavailable")
	}
	m.imageKey = string(match[1])
	data, ct := manwaDecode(b, m.imageKey)
	if ct == "" {
		return nil, "", errors.New("Manwa image could not be decoded")
	}
	return data, ct, nil
}

func manwaDecode(body []byte, key string) ([]byte, string) {
	if key == "" || len(body) <= aes.BlockSize || len(body)%aes.BlockSize != 0 {
		return nil, ""
	}
	keyBytes := make([]byte, 32)
	copy(keyBytes, key)
	block, _ := aes.NewCipher(keyBytes)
	plain := make([]byte, len(body)-aes.BlockSize)
	cipher.NewCBCDecrypter(block, body[:aes.BlockSize]).CryptBlocks(plain, body[aes.BlockSize:])
	padding := int(plain[len(plain)-1])
	if padding < 1 || padding > aes.BlockSize {
		return nil, ""
	}
	for _, value := range plain[len(plain)-padding:] {
		if int(value) != padding {
			return nil, ""
		}
	}
	plain = plain[:len(plain)-padding]
	return plain, cbz.ContentType(plain)
}

func (m *manwa) base() string {
	return strings.TrimRight(m.setting("mirror", "https://manwauu.cc"), "/")
}

func (m *manwa) api(ctx context.Context, method, route string, payload any) (map[string]any, error) {
	base := m.base()
	h := headers(base + "/cate/")
	h["Accept"] = "application/json"
	h["Origin"] = base
	var body []byte
	if payload != nil {
		body, _ = json.Marshal(payload)
		h["Content-Type"] = "application/json"
		h["X-Requested-With"] = "XMLHttpRequest"
		h["Referer"] = base + "/cate?page=1"
		h["Cookie"] = "route_idx=0; typeId=0"
	}
	b, _, err := m.http.Request(ctx, method, base+route, h, body, 8<<20)
	if err != nil {
		return nil, err
	}
	result, err := decode(b)
	if err != nil {
		return nil, err
	}
	if num(result["code"]) != 200 {
		return nil, fmt.Errorf("Manwa API code %d", num(result["code"]))
	}
	return obj(result["data"]), nil
}

func (m *manwa) manga(value map[string]any) MangaDetails {
	return MangaDetails{URL: first(pathOnly(str(value["url"])), "/comic/"+str(value["id"])), Title: str(value["title"]), Author: str(value["author"]), Thumbnail: resolve(m.base(), str(val(value, "cover", "pic"))), Description: str(val(value, "intro", "description")), Genres: strings.FieldsFunc(str(value["tags"]), func(r rune) bool { return r == ',' || r == '，' || r == '|' })}
}

func (m *manwa) category(ctx context.Context, p, sort int) (*MangaPage, error) {
	payload := map[string]any{"page": map[string]int{"page": p, "pageSize": 36}, "sort": sort, "comic": map[string]any{"typeId": 0, "areaId": 0, "tag": "", "status": -1, "level": 0, "day": 0}}
	data, e := m.api(ctx, "POST", "/api/cate", payload)
	return m.listing(data, p, 36, e)
}
func (m *manwa) listing(data map[string]any, p, size int, e error) (*MangaPage, error) {
	if e != nil {
		return nil, e
	}
	out := &MangaPage{HasNextPage: p*size < num(data["total"])}
	for _, item := range arr(data["list"]) {
		v := obj(item)
		if title := m.manga(v); title.Title != "" {
			out.Mangas = append(out.Mangas, title)
		}
	}
	return out, nil
}
func (m *manwa) Popular(ctx context.Context, p int) (*MangaPage, error) { return m.category(ctx, p, 0) }
func (m *manwa) Latest(ctx context.Context, p int) (*MangaPage, error)  { return m.category(ctx, p, 3) }
func (m *manwa) Search(ctx context.Context, p int, q string) (*MangaPage, error) {
	if strings.TrimSpace(q) == "" {
		return m.Popular(ctx, p)
	}
	v, e := m.api(ctx, "GET", "/api/search"+args("type", "mh", "page", strconv.Itoa(p), "pageSize", "20", "keyword", q), nil)
	return m.listing(v, p, 20, e)
}
func numericSegment(raw string) (string, error) {
	parts := segments(raw)
	id := parts[len(parts)-1]
	if _, e := strconv.ParseUint(id, 10, 64); e != nil {
		return "", errors.New("invalid upstream numeric ID")
	}
	return id, nil
}
func (m *manwa) MangaDetails(ctx context.Context, raw string) (*MangaDetails, error) {
	id, e := numericSegment(raw)
	if e != nil {
		return nil, e
	}
	data, e := m.api(ctx, "GET", "/api/comic/"+id+"/", nil)
	if e != nil {
		return nil, e
	}
	if item := obj(data["comic"]); item != nil {
		data = item
	}
	return withTitle(m.manga(data))
}
func (m *manwa) ChapterList(ctx context.Context, raw string) ([]ChapterInfo, error) {
	id, e := numericSegment(raw)
	if e != nil {
		return nil, e
	}
	data, e := m.api(ctx, "GET", "/api/comic/"+id+"/chapters", nil)
	if e != nil {
		return nil, e
	}
	var out []ChapterInfo
	for _, item := range arr(data["list"]) {
		v := obj(item)
		out = append(out, ChapterInfo{URL: "/comic/" + first(str(val(v, "comicId", "comic_id")), id) + "/" + str(v["id"]), Name: str(v["title"]), Number: float64(num(val(v, "sortId", "sort_id"))), Uploaded: int64(num(val(v, "editTime", "edit_time"))) * 1000})
	}
	return nonempty(chapterOrder(out), "Manwa chapters")
}
func (m *manwa) PageList(ctx context.Context, raw string) ([]PageInfo, error) {
	id, e := numericSegment(raw)
	if e != nil {
		return nil, e
	}
	var out []PageInfo
	for page := 1; page <= 30; page++ {
		data, e := m.api(ctx, "GET", "/api/comic/image/"+id+args("page", strconv.Itoa(page), "page_size", "9999"), nil)
		if e != nil {
			return nil, e
		}
		images := arr(data["images"])
		for _, item := range images {
			if u := str(obj(item)["url"]); u != "" {
				imageURL := resolve(m.base(), u)
				if origin := m.setting("image_origin", ""); origin != "" {
					imageURL = resolve(origin, pathOnly(imageURL))
				}
				out = append(out, PageInfo{ImageURL: imageURL, Headers: headers(m.base() + "/")})
			}
		}
		paging := obj(data["pagination"])
		total := num(val(paging, "total", "count"))
		pages := num(val(paging, "totalPages", "total_pages", "pages", "lastPage"))
		if len(images) == 0 || page >= pages && (total == 0 || len(out) >= total) {
			return nonempty(out, "Manwa pages")
		}
	}
	return nil, errors.New("Manwa pagination exceeded limit")
}

type vomic struct{ native }

func (v *vomic) PrefSchema() []PrefField {
	return append(v.native.PrefSchema(), mirrors("api_origin", "API 线路", "https://api.vomicmh.com/pics_new/pics"), PrefField{Key: "session_token", Label: "会话令牌", Kind: "password", Secret: true})
}
func (v *vomic) base() string {
	return strings.TrimRight(v.setting("api_origin", "https://api.vomicmh.com/pics_new/pics"), "/")
}
func (v *vomic) api(ctx context.Context, route string) (any, error) {
	h := headers("https://vomicmh.com/")
	h["Accept"] = "application/json"
	h["name"], h["platform"], h["version"] = "pics", "android", "1.0.10"
	h["showsuccess"], h["showtoast"] = "false", "false"
	if token := v.setting("session_token", ""); token != "" && strings.HasPrefix(v.base(), "https://") {
		h["Authorization"] = token
	}
	b, _, e := v.http.Get(ctx, v.base()+route, h, 8<<20)
	if e != nil {
		return nil, e
	}
	m, e := decode(b)
	if e != nil {
		return nil, e
	}
	code := num(m["code"])
	if code != 0 && code != 200 {
		return nil, fmt.Errorf("Vomic API code %d", code)
	}
	return m["data"], nil
}
func (v *vomic) manga(m map[string]any) MangaDetails {
	status := "UNKNOWN"
	switch str(m["process"]) {
	case "連載中", "连载中":
		status = "ONGOING"
	case "已完結", "已完结":
		status = "COMPLETED"
	}
	return MangaDetails{URL: str(m["id"]), Title: str(m["name"]), Description: str(m["intro"]), Author: str(m["author"]), Thumbnail: resolve("https://vomicmh.com/", str(m["cover"])), Genres: strings.FieldsFunc(str(m["tags"]), func(r rune) bool { return r == ',' || r == '|' }), Status: status}
}
func (v *vomic) listing(ctx context.Context, page, size int, route string) (*MangaPage, error) {
	data, e := v.api(ctx, route)
	if e != nil {
		return nil, e
	}
	list := arr(data)
	if list == nil {
		list = arr(val(obj(data), "list", "data", "items"))
	}
	out := &MangaPage{HasNextPage: len(list) >= size}
	for _, item := range list {
		if m := v.manga(obj(item)); m.Title != "" && m.URL != "" {
			out.Mangas = append(out.Mangas, m)
		}
	}
	return out, nil
}
func (v *vomic) category(ctx context.Context, page int, sort string) (*MangaPage, error) {
	return v.listing(ctx, page, 12, "/c/getCartoonList"+args("cat_id", "0", "page", strconv.Itoa(page), "limit", "12", "sort", sort, "sex", "", "process", "", "creativity", "全部"))
}
func (v *vomic) Popular(ctx context.Context, page int) (*MangaPage, error) {
	return v.category(ctx, page, "hot_value")
}
func (v *vomic) Latest(ctx context.Context, page int) (*MangaPage, error) {
	return v.category(ctx, page, "process_at")
}
func (v *vomic) Search(ctx context.Context, page int, q string) (*MangaPage, error) {
	return v.listing(ctx, page, 10, "/c/getCartoonList"+args("keyword", q, "page", strconv.Itoa(page), "limit", "10"))
}
func (v *vomic) detail(ctx context.Context, raw string) (map[string]any, error) {
	id, e := numericSegment(raw)
	if e != nil {
		return nil, e
	}
	data, e := v.api(ctx, "/c/getCartoonInfoV1"+args("car_id", id, "comment_id", ""))
	return obj(data), e
}
func (v *vomic) MangaDetails(ctx context.Context, raw string) (*MangaDetails, error) {
	data, e := v.detail(ctx, raw)
	if e != nil {
		return nil, e
	}
	return withTitle(v.manga(data))
}
func (v *vomic) ChapterList(ctx context.Context, raw string) ([]ChapterInfo, error) {
	data, e := v.detail(ctx, raw)
	if e != nil {
		return nil, e
	}
	var out []ChapterInfo
	for _, group := range arr(data["chapter_list"]) {
		for _, item := range arr(obj(group)["values"]) {
			m := obj(item)
			id := str(m["id"])
			if id == "" {
				continue
			}
			date, _ := time.ParseInLocation("2006-01-02 15:04:05", str(m["created_at"]), time.FixedZone("UTC+8", 8*3600))
			ch := ChapterInfo{URL: first(str(m["car_id"]), str(data["id"])) + "/" + id, Name: str(m["name"]), Scanlator: str(m["group_name"])}
			if !date.IsZero() {
				ch.Uploaded = date.UnixMilli()
			}
			out = append(out, ch)
		}
	}
	return nonempty(chapterOrder(out), "Vomic chapters")
}
func (v *vomic) PageList(ctx context.Context, raw string) ([]PageInfo, error) {
	id, e := numericSegment(raw)
	if e != nil {
		return nil, e
	}
	data, e := v.api(ctx, "/c/getChapterInfo"+args("c_id", id, "clarity", "gq"))
	if e != nil {
		return nil, e
	}
	var out []PageInfo
	for _, item := range arr(obj(data)["img_list"]) {
		if u := str(obj(item)["url"]); u != "" {
			out = append(out, PageInfo{ImageURL: resolve("https://vomicmh.com/", u), Headers: headers("https://vomicmh.com/")})
		}
	}
	return nonempty(out, "Vomic pages")
}
