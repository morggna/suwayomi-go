package graphql

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
	"suwayomi-go/internal/auth"
	"suwayomi-go/internal/cbz"
	"suwayomi-go/internal/db"
	"suwayomi-go/internal/download"
	"suwayomi-go/internal/source"
)

func TestClientContract(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	database, e := db.Open(filepath.Join(dir, "test.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer database.Close()
	registry := source.NewRegistry()
	source.Builtins(registry, dir)
	hash, _ := bcrypt.GenerateFromPassword([]byte("fixture-password"), bcrypt.MinCost)
	a := auth.Auth{Mode: "UI_LOGIN", Username: "reader", PasswordHash: string(hash), Secret: bytes.Repeat([]byte{1}, 32)}
	dl := &download.Manager{DB: database, Sources: registry, Dir: dir}
	defer dl.Stop()
	h, e := (&Server{DB: database, Sources: registry, Downloads: dl, Auth: a}).Handler()
	if e != nil {
		t.Fatal(e)
	}
	image := []byte{255, 216, 255, 224, 0, 16}
	path := filepath.Join("Local source", "Test", "1.cbz")
	if e = cbz.Write(dir, path, 1, func(int) ([]byte, string, error) { return image, "image/jpeg", nil }); e != nil {
		t.Fatal(e)
	}
	mid, e := db.PutManga(ctx, database, db.Manga{SourceID: "0", URL: "Test", Title: "Test", InLibrary: true}, true)
	if e != nil {
		t.Fatal(e)
	}
	cid, e := db.PutChapter(ctx, database, db.Chapter{MangaID: mid, URL: "Test/1.cbz", Name: "1", Order: 1, Read: true, LastRead: 123}, true)
	if e != nil {
		t.Fatal(e)
	}
	var bearer string
	run := func(q string, vars map[string]any, code string) map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"query": q, "variables": vars})
		r := httptest.NewRequest("POST", "/api/graphql", bytes.NewReader(body))
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var res struct {
			Data   map[string]any
			Errors []struct {
				Message    string
				Extensions map[string]any
			}
		}
		wantStatus := 200
		if code == "UNAUTHENTICATED" {
			wantStatus = 401
		}
		if w.Code != wantStatus || json.Unmarshal(w.Body.Bytes(), &res) != nil {
			t.Fatalf("invalid response status %d", w.Code)
		}
		if wantStatus == 401 {
			var raw map[string]json.RawMessage
			if json.Unmarshal(w.Body.Bytes(), &raw) != nil || string(raw["data"]) != "null" {
				t.Fatal("unauthenticated data must be null")
			}
		}
		if code == "" && len(res.Errors) > 0 {
			t.Fatalf("%s: %v", q, res.Errors)
		}
		if code != "" && (len(res.Errors) != 1 || res.Errors[0].Extensions["code"] != code) {
			t.Fatalf("expected %s: %v", code, res.Errors)
		}
		return res.Data
	}
	run(`{__schema{queryType{name} mutationType{name}}}`, nil, "")
	bearer = "old-java-fixture"
	run(`{sources{nodes{id displayName lang iconUrl supportsLatest}}}`, nil, "UNAUTHENTICATED")
	bearer = ""
	run(`mutation{refreshToken(input:{refreshToken:"invalid"}){accessToken}}`, nil, "UNAUTHENTICATED")
	run(`mutation{login(input:{username:"bad",password:"bad"}){accessToken refreshToken}}`, nil, "UNAUTHENTICATED")
	run(`mutation($input:LoginInput!){login(input:$input){accessToken}}`, map[string]any{"input": map[string]any{"username": "reader", "password": "fixture-password"}}, "")
	login := object(run(`mutation($input:LoginInput!){login(input:$input){accessToken refreshToken}}`, map[string]any{"input": map[string]any{"username": "reader", "password": "fixture-password"}}, "")["login"])
	bearer = text(login["accessToken"])
	run(`mutation($input:RefreshTokenInput!){refreshToken(input:$input){accessToken}}`, map[string]any{"input": map[string]any{"refreshToken": login["refreshToken"]}}, "")
	const fields = `pkgName name lang versionName versionCodeLong iconUrl isInstalled hasUpdate isObsolete isNsfw repo`
	tests := []struct {
		q    string
		in   any
		code string
	}{
		{`{ categories(order:[{by:ORDER,byType:ASC}]){nodes{id name order default isDefaultCategory mangas{totalCount nodes{id}}}}
     mangas(condition:{inLibrary:true}){nodes{id title thumbnailUrl thumbnailUrlLastFetched unreadCount
     lastReadChapter{id lastReadAt} firstUnreadChapter{id name chapterNumber lastPageRead isRead sourceOrder}}} }`, nil, ""},
		{`query($id:Int!){manga(id:$id){id title thumbnailUrl thumbnailUrlLastFetched initialized inLibrary categories{nodes{id name order default isDefaultCategory}} author artist description genre status source{displayName}
    firstUnreadChapter{id name chapterNumber lastPageRead isRead sourceOrder}}
    chapters(condition:{mangaId:$id},order:[{by:SOURCE_ORDER,byType:DESC}]){
    nodes{id name isRead isDownloaded lastPageRead lastReadAt uploadDate fetchedAt chapterNumber scanlator sourceOrder}}}`, nil, ""},
		{`mutation($input:FetchMangaAndChaptersInput!){fetchMangaAndChapters(input:$input){__typename}}`, map[string]any{"id": mid, "fetchManga": true, "fetchChapters": true}, ""},
		{`{settings{extensionRepos}}`, nil, ""},
		{`mutation($input:AddExtensionStoreInput!){addExtensionStore(input:$input){extensionStore{indexUrl}}}`, map[string]any{"indexUrl": "https://example.test/index.json"}, "READ_ONLY"},
		{`mutation($input:RemoveExtensionStoreInput!){removeExtensionStore(input:$input){extensionStore{indexUrl}}}`, map[string]any{"indexUrl": "https://example.test/index.json"}, "READ_ONLY"},
		{`{extensions{nodes{` + fields + `}}}`, nil, ""},
		{`mutation{fetchExtensions(input:{}){extensions{` + fields + `}}}`, nil, ""},
		{`mutation($input:UpdateExtensionInput!){updateExtension(input:$input){extension{` + fields + `}}}`, map[string]any{"id": "eu.kanade.tachiyomi.extension.zh.copymanga", "patch": map[string]bool{"uninstall": true}}, "READ_ONLY"},
		{`{sources{nodes{id displayName lang iconUrl supportsLatest}}}`, nil, ""},
		{`mutation($input:FetchSourceMangaInput!){fetchSourceManga(input:$input){hasNextPage mangas{id title inLibrary thumbnailUrl thumbnailUrlLastFetched}}}`, map[string]any{"source": "0", "page": 1, "type": "POPULAR"}, ""},
		{`mutation($input:UpdateMangaInput!){updateManga(input:$input){manga{id}}}`, map[string]any{"id": mid, "patch": map[string]bool{"inLibrary": true}}, ""},
		{`mutation($input:UpdateMangaCategoriesInput!){updateMangaCategories(input:$input){manga{id}}}`, map[string]any{"id": mid, "patch": map[string][]int{"addToCategories": {0}, "removeFromCategories": {}}}, ""},
		{`mutation($input:FetchChapterPagesInput!){fetchChapterPages(input:$input){chapter{id name lastPageRead isRead} pages}}`, map[string]any{"chapterId": cid}, ""},
		{`mutation($input:UpdateChapterInput!){updateChapter(input:$input){chapter{id lastReadAt lastPageRead isRead}}}`, map[string]any{"id": cid, "patch": map[string]any{"lastPageRead": 1}}, ""},
		{`mutation($input:UpdateChapterInput!){updateChapter(input:$input){chapter{id lastReadAt lastPageRead isRead}}}`, map[string]any{"id": -1, "patch": map[string]any{"lastPageRead": 1}}, "NOT_FOUND"},
		{`query ReadUndownloaded { chapters(filter: { inLibrary: { equalTo: true } isDownloaded: { equalTo: false } and: [{ or: [{ isRead: { equalTo: true } } { lastReadAt: { greaterThan: "0" } } { lastPageRead: { greaterThan: 0 } }] }] } first: 500 order: [{ by: LAST_READ_AT, byType: DESC }]) { totalCount nodes { id name lastReadAt manga { id title inLibrary } } } downloadStatus { state queue { state chapter { id } } } }`, nil, ""},
		{`mutation EnqueueReadChapters($ids: [Int!]!) { enqueueChapterDownloads(input: { ids: $ids }) { downloadStatus { state queue { state chapter { id } } } } }`, nil, ""},
		{`mutation StartReadDownloads { startDownloader(input: {}) { downloadStatus { state } } }`, nil, ""},
	}
	for _, test := range tests {
		vars := map[string]any{"id": mid, "ids": []int{cid}}
		if test.in != nil {
			vars["input"] = test.in
		}
		run(test.q, vars, test.code)
	}
	for _, feed := range []struct{ filter, sort string }{{`inLibrary:{equalTo:true}`, "FETCHED_AT"}, {`lastReadAt:{isNull:false,notEqualToAll:["0"]}`, "LAST_READ_AT"}} {
		q := `query($cursor:Cursor){chapters(first:50,after:$cursor,filter:{FILTER},order:[{by:SORT,byType:DESC},{by:SOURCE_ORDER,byType:DESC},{by:ID,byType:DESC}]){pageInfo{endCursor hasNextPage} nodes{id name fetchedAt uploadDate lastReadAt lastPageRead isRead sourceOrder manga{id title thumbnailUrl thumbnailUrlLastFetched}}}}`
		data := run(strings.NewReplacer("FILTER", feed.filter, "SORT", feed.sort).Replace(q), nil, "")
		nodes := object(data["chapters"])["nodes"].([]any)
		if len(nodes) != 1 {
			t.Fatal("unexpected feed size")
		}
		if _, ok := object(nodes[0])["lastReadAt"].(string); !ok {
			t.Fatal("lastReadAt must be a string")
		}
	}
	run(`{chapters(first:1,after:"MA"){totalCount nodes{id} pageInfo{hasNextPage}}}`, nil, "")
}
