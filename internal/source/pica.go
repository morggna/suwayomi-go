package source

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"
)

type pica struct {
	native
	mu          sync.Mutex
	session     string
	credentials [6]string
}

const picaCanonical = "https://picaapi.picacomic.com"

func (p *pica) PrefSchema() []PrefField {
	return append(p.native.PrefSchema(), choice("channel", "分流通道", "select", "2", PrefOption{"1", "分流一"}, PrefOption{"2", "分流二"}, PrefOption{"3", "分流三"}),
		PrefField{Key: "api_key", Label: "API 密钥", Kind: "password", Secret: true}, PrefField{Key: "signing_key", Label: "签名密钥", Kind: "password", Secret: true}, PrefField{Key: "session_token", Label: "会话令牌", Kind: "password", Secret: true})
}
func (p *pica) origin() string { return strings.TrimRight(p.setting("mirror", picaCanonical), "/") }
func picaSignature(route, stamp, nonce, method, key, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strings.ToLower(strings.TrimPrefix(route, "/") + stamp + nonce + method + key)))
	return hex.EncodeToString(mac.Sum(nil))
}
func (p *pica) request(ctx context.Context, settings native, method, route, session string, payload any) (map[string]any, error) {
	origin := strings.TrimRight(settings.setting("mirror", picaCanonical), "/")
	if !p.http.allowPrivate && !strings.HasPrefix(strings.ToLower(origin), "https://") {
		return nil, errors.New("Pica mirror must use HTTPS")
	}
	key, secret := settings.setting("api_key", ""), settings.setting("signing_key", "")
	if key == "" || secret == "" {
		return nil, errors.New("Pica protocol signing settings are missing")
	}
	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := hex.EncodeToString(randBytes16())
	h := map[string]string{"api-key": key, "app-channel": settings.setting("channel", "2"), "app-version": "2.2.1.3.3.4", "app-uuid": "defaultUuid", "app-platform": "android", "app-build-version": "44", "User-Agent": "okhttp/3.8.1", "Accept": "application/vnd.picacomic.com.v1+json", "image-quality": settings.setting("quality", "original"), "Content-Type": "application/json; charset=UTF-8", "time": stamp, "nonce": nonce, "signature": picaSignature(route, stamp, nonce, method, key, secret)}
	if session != "" {
		h["Authorization"] = session
	}
	var body []byte
	if payload != nil {
		body, _ = json.Marshal(payload)
	}
	b, _, e := p.http.Request(ctx, method, origin+route, h, body, 8<<20)
	if e != nil {
		return nil, e
	}
	m, e := decode(b)
	if e != nil {
		return nil, e
	}
	if d := obj(m["data"]); d != nil {
		return d, nil
	}
	return nil, errors.New("Pica API response has no data")
}
func randBytes16() []byte { b := make([]byte, 16); rand.Read(b); return b }
func (p *pica) token(ctx context.Context, settings native, expired string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	creds := [6]string{settings.setting("username", ""), settings.setting("password", ""), settings.setting("mirror", picaCanonical), settings.setting("session_token", ""), settings.setting("api_key", ""), settings.setting("signing_key", "")}
	if p.credentials != creds {
		p.session = ""
		p.credentials = creds
	}
	if p.session != "" && p.session != expired {
		return p.session, nil
	}
	if expired == "" {
		if token := creds[3]; token != "" {
			p.session = token
			return token, nil
		}
	}
	if creds[0] == "" || creds[1] == "" {
		return "", errors.New("Pica requires an account")
	}
	m, e := p.request(ctx, settings, "POST", "/auth/sign-in", "", map[string]string{"email": creds[0], "password": creds[1]})
	if e != nil {
		return "", e
	}
	p.session = str(m["token"])
	if p.session == "" {
		return "", errors.New("Pica login rejected")
	}
	return p.session, nil
}
func (p *pica) api(ctx context.Context, method, route string, body any) (map[string]any, error) {
	settings := p.native
	if settings.prefs != nil {
		values := settings.prefs(p.ID())
		settings.prefs = func(string) map[string]string { return values }
	}
	token, e := p.token(ctx, settings, "")
	if e != nil {
		return nil, e
	}
	m, e := p.request(ctx, settings, method, route, token, body)
	if errors.Is(e, HTTPError(401)) {
		fresh, e := p.token(ctx, settings, token)
		if e != nil {
			return nil, e
		}
		return p.request(ctx, settings, method, route, fresh, body)
	}
	return m, e
}
func picaImage(m map[string]any) string {
	server, asset := str(m["fileServer"]), str(m["path"])
	if server == "" || asset == "" {
		return ""
	}
	return strings.TrimRight(server, "/") + "/static/" + strings.TrimLeft(asset, "/")
}
func picaManga(m map[string]any) MangaDetails {
	status := "ONGOING"
	if m["finished"] == true {
		status = "COMPLETED"
	}
	return MangaDetails{URL: picaCanonical + "/comics/" + str(m["_id"]), Title: str(m["title"]), Author: str(m["author"]), Artist: str(m["artist"]), Description: str(m["description"]), Genres: texts(val(m, "tags", "categories")), Status: status, Thumbnail: picaImage(obj(m["thumb"]))}
}
func (p *pica) listing(ctx context.Context, method, route string, body any) (*MangaPage, error) {
	m, e := p.api(ctx, method, route, body)
	if e != nil {
		return nil, e
	}
	a := arr(m["comics"])
	out := &MangaPage{}
	if page := obj(m["comics"]); page != nil {
		a = arr(page["docs"])
		out.HasNextPage = num(page["page"]) < num(page["pages"])
	} else {
		out.HasNextPage = len(a) > 0
	}
	for _, v := range a {
		out.Mangas = append(out.Mangas, picaManga(obj(v)))
	}
	return out, nil
}
func (p *pica) Popular(ctx context.Context, page int) (*MangaPage, error) {
	return p.listing(ctx, "GET", "/comics?page="+strconv.Itoa(page)+"&s=dd", nil)
}
func (p *pica) Latest(ctx context.Context, page int) (*MangaPage, error) {
	return p.listing(ctx, "GET", "/comics/random", nil)
}
func (p *pica) Search(ctx context.Context, page int, q string) (*MangaPage, error) {
	if q == "" {
		return p.Popular(ctx, page)
	}
	return p.listing(ctx, "POST", "/comics/advanced-search?page="+strconv.Itoa(page), map[string]string{"keyword": q, "sort": "dd"})
}
func picaPath(raw string, chapter bool) (string, error) {
	parts := segments(raw)
	if !chapter && len(parts) == 2 && parts[0] == "comics" && parts[1] != "" {
		return "/" + strings.Join(parts, "/"), nil
	}
	if chapter && len(parts) == 4 && parts[0] == "comics" && parts[2] == "order" {
		if _, e := strconv.Atoi(parts[3]); e == nil {
			return "/" + strings.Join(parts, "/"), nil
		}
	}
	return "", errors.New("invalid Pica URL")
}
func (p *pica) MangaDetails(ctx context.Context, raw string) (*MangaDetails, error) {
	path, e := picaPath(raw, false)
	if e != nil {
		return nil, e
	}
	m, e := p.api(ctx, "GET", path, nil)
	if e != nil {
		return nil, e
	}
	return withTitle(picaManga(obj(m["comic"])))
}
func (p *pica) pageDocs(ctx context.Context, path, key string) ([]any, error) {
	var out []any
	for i := 1; i <= 1000; i++ {
		data, e := p.api(ctx, "GET", path+"?page="+strconv.Itoa(i), nil)
		if e != nil {
			return nil, e
		}
		m := obj(data[key])
		if m == nil {
			return nil, errors.New("Pica page data missing")
		}
		out = append(out, arr(m["docs"])...)
		if i >= num(m["pages"]) {
			return out, nil
		}
	}
	return nil, errors.New("Pica page count exceeds limit")
}
func (p *pica) ChapterList(ctx context.Context, raw string) ([]ChapterInfo, error) {
	path, e := picaPath(raw, false)
	if e != nil {
		return nil, e
	}
	docs, e := p.pageDocs(ctx, path+"/eps", "eps")
	if e != nil {
		return nil, e
	}
	var list []ChapterInfo
	for _, doc := range docs {
		v := obj(doc)
		order := num(v["order"])
		date, _ := time.Parse(time.RFC3339, str(v["updated_at"]))
		c := ChapterInfo{URL: picaCanonical + path + "/order/" + strconv.Itoa(order), Name: str(v["title"]), Number: float64(order)}
		if !date.IsZero() {
			c.Uploaded = date.UnixMilli()
		}
		list = append(list, c)
	}
	return nonempty(chapterOrder(list), "Pica chapters")
}
func (p *pica) PageList(ctx context.Context, raw string) ([]PageInfo, error) {
	path, e := picaPath(raw, true)
	if e != nil {
		return nil, e
	}
	docs, e := p.pageDocs(ctx, path+"/pages", "pages")
	if e != nil {
		return nil, e
	}
	var list []PageInfo
	for _, doc := range docs {
		u := picaImage(obj(obj(doc)["media"]))
		if u != "" {
			list = append(list, PageInfo{ImageURL: u, Headers: map[string]string{"User-Agent": "okhttp/3.8.1"}})
		}
	}
	return nonempty(list, "Pica pages")
}
