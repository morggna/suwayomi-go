package migrate

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"suwayomi-go/internal/cbz"
	"suwayomi-go/internal/db"
	"suwayomi-go/internal/download"
)

func TestImportAndReconcile(t *testing.T) {
	const sourceID = "4654438345013653772"
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/api/v1/manga/15/thumbnail" && r.Header.Get("Authorization") == "Bearer fixture" {
			w.Write([]byte{255, 216, 255, 224, 0, 16})
			return
		}
		var body struct {
			Query     string
			Variables map[string]any
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || r.URL.Path != "/api/graphql" || r.Method != "POST" {
			http.Error(w, "invalid request", 400)
			return
		}
		if strings.Contains(body.Query, "login(") {
			w.Write([]byte(`{"data":{"login":{"accessToken":"fixture"}}}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer fixture" || strings.Contains(body.Query, "mutation") {
			http.Error(w, "invalid operation", 401)
			return
		}
		var response string
		switch {
		case strings.Contains(body.Query, "mangas("):
			if body.Variables["after"] == "next" {
				response = `{"mangas":{"pageInfo":{"hasNextPage":false},"nodes":[]}}`
			} else {
				response = `{"mangas":{"pageInfo":{"endCursor":"next","hasNextPage":true},"nodes":[{"id":15,"sourceId":"` + sourceID + `","url":"/book/1","title":"A/B","inLibrary":true,"categories":{"nodes":[{"id":1}]}}]}}`
			}
		case strings.Contains(body.Query, "chapters("):
			response = `{"chapters":{"pageInfo":{"hasNextPage":false},"nodes":[{"id":19,"mangaId":15,"url":"/chapter/1","name":"Ch. 1","isRead":true,"lastPageRead":5,"lastReadAt":"123","sourceOrder":7}]}}`
		case strings.Contains(body.Query, "categories"):
			response = `{"categories":{"nodes":[{"id":0,"name":"Default","isDefaultCategory":true},{"id":1,"name":"Favorites","order":1}]}}`
		default:
			http.Error(w, "unknown operation", 400)
			return
		}
		w.Write([]byte(`{"data":` + response + `}`))
	}))
	defer server.Close()
	ctx := context.Background()
	dir := t.TempDir()
	d, e := db.Open(filepath.Join(dir, "database"))
	if e != nil {
		t.Fatal(e)
	}
	defer d.Close()
	p := download.ArchivePath("包子漫画Plus (ZH)", "A/B", "Ch. 1")
	if e = cbz.Write(dir, p, 1, func(int) ([]byte, string, error) { return []byte{255, 216, 255, 224, 0, 16}, "image/jpeg", nil }); e != nil {
		t.Fatal(e)
	}
	client, e := New(server.URL)
	if e != nil {
		t.Fatal(e)
	}
	client.CacheDir = filepath.Join(dir, "cache")
	client.http = server.Client()
	for range 2 {
		result, e := client.Run(ctx, d, dir, "reader", "fixture")
		if e != nil || result != (Result{2, 1, 1, 1}) {
			t.Fatal(result, e)
		}
	}
	if _, err := os.Stat(filepath.Join(client.CacheDir, "thumbnails", "15")); err != nil || client.CoversImported != 1 || client.CoversSkipped != 0 {
		t.Fatal("cover not migrated", err)
	}
	c, e := d.Chapter(ctx, 19)
	if e != nil || !c.Downloaded || c.CBZ != p || !c.Read || c.LastRead != 123 || c.LastPage != 5 || c.PageCount != 1 {
		t.Fatal("chapter and progress not preserved", e)
	}
	members, e := d.Memberships(ctx)
	if e != nil || !members[15][1] {
		t.Fatal("category membership not imported", e)
	}
}
