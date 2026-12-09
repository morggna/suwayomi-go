package source

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func fixtureNative(t *testing.T, handler http.HandlerFunc) native {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := NewHTTPClient("", HTTPClientOptions{AllowPrivateForTest: true})
	if err != nil {
		t.Fatal(err)
	}
	return native{http: client, prefs: func(string) map[string]string {
		return map[string]string{"mirror": server.URL, "api_origin": server.URL}
	}}
}

func TestBiliCatalogAndReader(t *testing.T) {
	b := bili{fixtureNative(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/top/weekvisit/1.html":
			w.Write([]byte(`<a class="book-layout" href="/detail/12.html"><img alt="Title" data-src="/cover.jpg"></a>`))
		case "/read/12/catalog":
			w.Write([]byte(`<a class="chapter-li-a" href="/read/12/1.html">One</a><a class="chapter-li-a" href="/read/12/2.html">Two</a>`))
		case "/read/12/2.html":
			w.Write([]byte(`<div id="acontentz"><img class="imagecontent" data-src="/2.webp"></div>`))
		default:
			http.NotFound(w, r)
		}
	})}
	ctx := context.Background()
	p, e := b.Popular(ctx, 1)
	if e != nil || len(p.Mangas) != 1 {
		t.Fatal("Bili listing", e)
	}
	c, e := b.ChapterList(ctx, p.Mangas[0].URL)
	if e != nil || len(c) != 2 || c[0].Name != "Two" {
		t.Fatal("Bili chapter order", e)
	}
	pages, e := b.PageList(ctx, c[0].URL)
	if e != nil || len(pages) != 1 || !strings.HasSuffix(pages[0].ImageURL, "/2.webp") {
		t.Fatal("Bili page", e)
	}
}

func TestHanimePerPageExtension(t *testing.T) {
	h := hanime{fixtureNative(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/comic/1/1":
			w.Write([]byte(`<img id="current-page-image" data-prefix="/img/" data-extension="jpg"><div class="comic-show-content-nav" data-pages="2"></div>`))
		case "/comic/1":
			w.Write([]byte(`<a href="/comic/1/2"><img data-srcset="/img/2t.webp 1x"></a>`))
		default:
			http.NotFound(w, r)
		}
	})}
	list, e := h.PageList(context.Background(), "/comic/1/1")
	if e != nil || len(list) != 2 || !strings.HasSuffix(list[0].ImageURL, "/img/1.jpg") || !strings.HasSuffix(list[1].ImageURL, "/img/2.webp") {
		t.Fatal("incorrect mixed extension order", e)
	}
}

func TestManwaDefaultsAndPages(t *testing.T) {
	m := manwa{native: fixtureNative(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/cate":
			var payload struct {
				Sort  int
				Comic struct{ Status, TypeID int }
			}
			if e := json.NewDecoder(r.Body).Decode(&payload); e != nil || payload.Sort != 3 || payload.Comic.Status != -1 || payload.Comic.TypeID != 0 || r.Header.Get("X-Requested-With") != "XMLHttpRequest" {
				t.Error("incorrect Manwa payload or headers")
			}
			w.Write([]byte(`{"code":200,"data":{"list":[{"id":10,"title":"Fixture"}],"total":1}}`))
		case "/api/comic/image/15":
			if r.URL.Query().Get("page_size") != "9999" {
				t.Error("incorrect Manwa page size")
			}
			w.Write([]byte(`{"code":200,"data":{"images":[{"url":"/15.webp"}],"pagination":{"totalPages":1}}}`))
		default:
			http.NotFound(w, r)
		}
	})}
	ctx := context.Background()
	list, e := m.Latest(ctx, 1)
	if e != nil || len(list.Mangas) != 1 || list.Mangas[0].URL != "/comic/10" {
		t.Fatal("Manwa catalog", e)
	}
	pages, e := m.PageList(ctx, "/comic/10/15")
	if e != nil || len(pages) != 1 {
		t.Fatal("Manwa reader", e)
	}
}

func TestVomicGroupsAndClarity(t *testing.T) {
	v := vomic{fixtureNative(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/c/getCartoonInfoV1":
			w.Write([]byte(`{"code":200,"data":{"id":12,"name":"Fixture","chapter_list":[{"values":[{"car_id":12,"id":34,"name":"Chapter","group_name":"Group"}]}]}}`))
		case "/c/getChapterInfo":
			if r.URL.Query().Get("clarity") != "gq" || r.URL.Query().Get("c_id") != "34" {
				t.Error("incorrect Vomic chapter request")
			}
			w.Write([]byte(`{"code":200,"data":{"img_list":[{"url":"https://example.test/page.jpg"}]}}`))
		default:
			http.NotFound(w, r)
		}
	})}
	ctx := context.Background()
	c, e := v.ChapterList(ctx, "12")
	if e != nil || len(c) != 1 || c[0].URL != "12/34" || c[0].Scanlator != "Group" {
		t.Fatal("Vomic groups", e)
	}
	pages, e := v.PageList(ctx, c[0].URL)
	if e != nil || len(pages) != 1 {
		t.Fatal("Vomic pages", e)
	}
}
