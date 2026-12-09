package source

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/publicsuffix"
)

type noy struct {
	native
	session   sync.Mutex
	account   [3]string
	anonymous *HTTPClient
	signedIn  *HTTPClient
}

func (n *noy) PrefSchema() []PrefField {
	return append(n.native.PrefSchema(), mirrors("image_origin", "图床线路", "https://img.noymanga.com", "https://img.noyteam.online", "https://img.noy.asia"),
		choice("popular_period", "热门榜单周期", "select", "day", PrefOption{"day", "日榜"}, PrefOption{"week", "周榜"}, PrefOption{"month", "月榜"}),
		choice("allow_adult", "内容分级", "select", "both", PrefOption{"both", "全部内容"}, PrefOption{"adult", "仅成人"}, PrefOption{"normal", "仅全年龄"}))
}

func (n *noy) base() string {
	return strings.TrimRight(n.setting("mirror", "https://api.noymanga.com"), "/")
}
func (n *noy) imageBase() string {
	return n.setting("image_origin", strings.Replace(n.base(), "://api.", "://img.", 1))
}

func (n *noy) FetchImage(ctx context.Context, page PageInfo) ([]byte, string, error) {
	headers := make(map[string]string, len(page.Headers)+1)
	for key, value := range page.Headers {
		headers[key] = value
	}
	headers["User-Agent"] = "NoyAcg/3.0"
	page.Headers = headers
	n.session.Lock()
	client := n.anonymousClient()
	n.session.Unlock()
	return client.FetchImage(ctx, page)
}

// Called with session held. Only signedIn has a cookie jar.
func (n *noy) anonymousClient() *HTTPClient {
	if n.anonymous == nil {
		client := *n.http.client
		client.Jar = nil
		n.anonymous = &HTTPClient{client: &client, allowPrivate: n.http.allowPrivate, hosts: make(map[string]time.Time)}
	}
	return n.anonymous
}

func (n *noy) request(ctx context.Context, path string, form url.Values) (map[string]any, error) {
	const home = "https://noymanga.com"
	settings := n.native
	if settings.prefs != nil {
		values := settings.prefs(n.ID())
		settings.prefs = func(string) map[string]string { return values }
	}
	base := strings.TrimRight(settings.setting("mirror", "https://api.noymanga.com"), "/")
	target := resolve(base, path)
	apiURL, _ := url.Parse(target)
	homeURL, _ := url.Parse(home)
	h := map[string]string{"User-Agent": "NoyAcg/3.0", "allow-adult": settings.setting("allow_adult", "both"), "Content-Type": "application/x-www-form-urlencoded", "Origin": home, "Referer": home + "/"}
	method := "GET"
	if form != nil {
		method = "POST"
	}
	n.session.Lock()
	defer n.session.Unlock()
	account := [3]string{base, settings.setting("username", ""), settings.setting("password", "")}
	if n.account != account {
		n.account = account
		n.signedIn = nil
	}
	client := n.anonymousClient()
	official := apiURL != nil && apiURL.Scheme == "https" && apiURL.Host == "api.noymanga.com"
	if official && n.signedIn != nil {
		client = n.signedIn
	}
	call := func() (map[string]any, error) {
		b, _, e := client.Request(ctx, method, target, h, []byte(form.Encode()), 8<<20)
		if e != nil {
			return nil, e
		}
		return decode(b)
	}
	m, e := call()
	if e != nil || m["status"] != "login" {
		return m, e
	}
	if !official {
		return nil, errors.New("NoyAcg account login requires the official API origin")
	}
	if account[1] == "" || account[2] == "" {
		return nil, errors.New("NoyAcg requires an account")
	}
	httpClient := *n.http.client
	httpClient.Jar, _ = cookiejar.New(&cookiejar.Options{PublicSuffixList: publicsuffix.List})
	httpClient.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if originChanged(via[0].URL, r.URL) {
			return http.ErrUseLastResponse
		}
		return checkRedirect(r, via)
	}
	client = &HTTPClient{client: &httpClient, allowPrivate: n.http.allowPrivate, hosts: make(map[string]time.Time)}
	body := url.Values{"user": {account[1]}, "pass": {account[2]}}
	b, _, e := client.Request(ctx, "POST", home+"/api/login", h, []byte(body.Encode()), 1<<20)
	if e != nil {
		return nil, e
	}
	result, e := decode(b)
	if e != nil || result["status"] == "error" || result["status"] == "danger" {
		return nil, errors.New("NoyAcg login rejected")
	}
	httpClient.Jar.SetCookies(apiURL, httpClient.Jar.Cookies(homeURL))
	n.signedIn = client
	m, e = call()
	if e == nil && m["status"] == "login" {
		return nil, errors.New("NoyAcg session rejected")
	}
	return m, e
}
func (n *noy) manga(m map[string]any) MangaDetails {
	id := str(val(m, "Bid", "id", "bid"))
	status := "ONGOING"
	if num(val(m, "Mode", "mode")) == 0 || num(val(m, "Status", "status")) == 1 {
		status = "COMPLETED"
	}
	return MangaDetails{URL: id, Title: str(val(m, "Bookname", "name", "bookname")), Author: str(val(m, "Author", "author")), Description: str(val(m, "Description", "description")), Genres: append(strings.Fields(str(m["Ptag"])), texts(m["tags"])...), Status: status, Thumbnail: n.imageBase() + "/" + id + "/m1.webp"}
}
func (n *noy) listing(ctx context.Context, path string, page int, form url.Values) (*MangaPage, error) {
	form.Set("page", strconv.Itoa(page))
	m, e := n.request(ctx, path, form)
	if e != nil {
		return nil, e
	}
	out := &MangaPage{HasNextPage: page*20 < num(val(m, "len", "count"))}
	for _, item := range arr(val(m, "data", "info")) {
		out.Mangas = append(out.Mangas, n.manga(obj(item)))
	}
	return out, nil
}
func (n *noy) Popular(ctx context.Context, p int) (*MangaPage, error) {
	return n.listing(ctx, "/api/readLeaderboard", p, url.Values{"type": {n.setting("popular_period", "day")}})
}
func (n *noy) Latest(ctx context.Context, p int) (*MangaPage, error) {
	return n.listing(ctx, "/api/b1/booklist", p, url.Values{"sort": {"new"}})
}
func (n *noy) Search(ctx context.Context, p int, q string) (*MangaPage, error) {
	return n.listing(ctx, "/api/v4/search/fetch", p, url.Values{"value": {q}, "type": {"book"}})
}
func (n *noy) detail(ctx context.Context, id string) (map[string]any, error) {
	if _, e := strconv.ParseInt(id, 10, 64); e != nil {
		return nil, errors.New("invalid NoyAcg ID")
	}
	return n.request(ctx, "/api/v4/book/"+id+"?comment=false", nil)
}
func (n *noy) MangaDetails(ctx context.Context, path string) (*MangaDetails, error) {
	m, e := n.detail(ctx, segments(path)[0])
	if e != nil {
		return nil, e
	}
	return withTitle(n.manga(obj(obj(m["book"])["info"])))
}
func (n *noy) chapters(ctx context.Context, id string) ([]ChapterInfo, error) {
	m, e := n.detail(ctx, id)
	if e != nil {
		return nil, e
	}
	groups := obj(m["chapters"])
	var out []ChapterInfo
	for _, category := range arr(groups["categories"]) {
		c := obj(category)
		list := arr(obj(groups["data"])[str(c["id"])])
		for i := len(list) - 1; i >= 0; i-- {
			item := obj(list[i])
			count := num(item["count"])
			out = append(out, ChapterInfo{URL: id + "/" + str(item["id"]), Name: fmt.Sprintf("%s（%dP）", str(item["name"]), count), PageCount: count, Scanlator: str(c["name"]), Uploaded: int64(num(item["created_at"])) * 1000})
		}
	}
	if len(out) == 0 {
		b := obj(obj(m["book"])["info"])
		count := num(b["Len"])
		if count > 0 {
			out = append(out, ChapterInfo{URL: id, Name: fmt.Sprintf("單章節（%dP）", count), PageCount: count, Uploaded: int64(num(val(b, "Time", "time"))) * 1000})
		}
	}
	return nonempty(chapterOrder(out), "chapters")
}
func (n *noy) ChapterList(ctx context.Context, path string) ([]ChapterInfo, error) {
	return n.chapters(ctx, segments(path)[0])
}
func (n *noy) PageList(ctx context.Context, path string) ([]PageInfo, error) {
	chapters, e := n.chapters(ctx, segments(path)[0])
	if e != nil {
		return nil, e
	}
	for _, c := range chapters {
		if c.URL != strings.Trim(pathOnly(path), "/") {
			continue
		}
		if c.PageCount < 1 || c.PageCount > 20000 {
			return nil, errors.New("invalid NoyAcg page count")
		}
		out := make([]PageInfo, c.PageCount)
		for i := range out {
			out[i] = PageInfo{ImageURL: fmt.Sprintf("%s/%s/%d.webp", n.imageBase(), c.URL, i+1), Headers: map[string]string{"User-Agent": "NoyAcg/3.0"}}
		}
		return out, nil
	}
	return nil, errors.New("NoyAcg chapter not found")
}
