package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestOpenAndUpsert(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "db.sqlite")
	db, e := Open(file)
	if e != nil {
		t.Fatal(e)
	}
	for pragma, want := range map[string]string{"journal_mode": "wal", "busy_timeout": "5000", "foreign_keys": "1", "user_version": "1"} {
		var got string
		if e = db.QueryRow("PRAGMA " + pragma).Scan(&got); e != nil || got != want {
			t.Fatalf("%s = %s (%v)", pragma, got, e)
		}
	}
	id, e := PutManga(ctx, db, Manga{SourceID: "0", URL: "title", Title: "First", InLibrary: true}, true)
	if e != nil {
		t.Fatal(e)
	}
	second, e := PutManga(ctx, db, Manga{SourceID: "0", URL: "title", Title: "Updated"}, false)
	if e != nil || second != id {
		t.Fatal("unstable manga identity", e)
	}
	cid, e := PutChapter(ctx, db, Chapter{MangaID: id, URL: "chapter", Name: "First", Read: true, LastRead: 20}, true)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = PutChapter(ctx, db, Chapter{MangaID: id, URL: "chapter", Name: "Updated"}, false); e != nil {
		t.Fatal(e)
	}
	if e = db.SavePages(ctx, cid, []Page{{ImageURL: "https://example.test/1.jpg", Headers: map[string]string{"Referer": "https://example.test"}}}); e != nil {
		t.Fatal(e)
	}
	if e = db.Close(); e != nil {
		t.Fatal(e)
	}
	db, e = Open(file)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	c, e := db.Chapter(ctx, cid)
	if e != nil || !c.Read || c.LastRead != 20 || c.PageCount != 1 {
		t.Fatal("chapter state lost", e)
	}
	m, e := db.Manga(ctx, id)
	if e != nil || !m.InLibrary || m.Title != "Updated" {
		t.Fatal("manga state lost", e)
	}
	pages, e := db.Pages(ctx, cid)
	if e != nil || len(pages) != 1 || pages[0].Headers["Referer"] == "" {
		t.Fatal("page headers lost", e)
	}
	categories, e := db.Categories(ctx)
	if e != nil || len(categories) != 1 || categories[0].ID != 0 {
		t.Fatal("default category missing", e)
	}
}
