package download

import (
	"bytes"
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"suwayomi-go/internal/cbz"
	"suwayomi-go/internal/db"
	"suwayomi-go/internal/source"
)

type fixtureSource struct{ source.Descriptor }

func (fixtureSource) PageList(context.Context, string) ([]source.PageInfo, error) {
	return []source.PageInfo{{ImageURL: "fixture:page"}}, nil
}

type collisionSource struct{ fixtureSource }

func (collisionSource) PageList(_ context.Context, chapter string) ([]source.PageInfo, error) {
	return []source.PageInfo{{ImageURL: chapter}}, nil
}

func (collisionSource) FetchImage(_ context.Context, page source.PageInfo) ([]byte, string, error) {
	return append([]byte{255, 216, 255, 224, 0, 16}, page.ImageURL...), "image/jpeg", nil
}

func TestCollidingChapterNamesPublishDistinctArchives(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	database, err := db.Open(filepath.Join(dir, "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	registry := source.NewRegistry()
	adapter := collisionSource{fixtureSource{source.Descriptor{SourceID: "99", SourceName: "Fixture"}}}
	registry.Register(adapter)
	manager := &Manager{DB: database, Sources: registry, Dir: dir}
	mangaID, err := db.PutManga(ctx, database, db.Manga{SourceID: adapter.ID(), Title: "Title", URL: "/title"}, false)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]int, 2)
	for i, name := range []string{"Chapter / 1", "Chapter : 1"} {
		ids[i], err = db.PutChapter(ctx, database, db.Chapter{MangaID: mangaID, Name: name, URL: name}, false)
		if err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := manager.download(ctx, id); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	paths := map[string]bool{}
	for _, id := range ids {
		chapter, err := database.Chapter(ctx, id)
		if err != nil || !chapter.Downloaded || paths[chapter.CBZ] {
			t.Fatalf("invalid archive ownership for chapter %d", id)
		}
		paths[chapter.CBZ] = true
		got, _, err := cbz.Read(dir, chapter.CBZ, 0)
		if err != nil || !bytes.HasSuffix(got, []byte(chapter.URL)) {
			t.Fatalf("wrong archive bytes for chapter %d", id)
		}
	}
}

func (fixtureSource) FetchImage(context.Context, source.PageInfo) ([]byte, string, error) {
	return []byte{255, 216, 255, 224, 0, 16}, "image/jpeg", nil
}

func TestWorkerPublishesAndPersists(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	database, err := db.Open(filepath.Join(dir, "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	registry := source.NewRegistry()
	adapter := fixtureSource{source.Descriptor{SourceID: "99", SourceName: "Fixture"}}
	registry.Register(adapter)
	manager := &Manager{DB: database, Sources: registry, Dir: dir}
	defer manager.Stop()
	mangaID, err := db.PutManga(ctx, database, db.Manga{SourceID: adapter.ID(), Title: "A/B", URL: "/fixture"}, false)
	if err != nil {
		t.Fatal(err)
	}
	chapterID, err := db.PutChapter(ctx, database, db.Chapter{MangaID: mangaID, Name: "01", URL: "/chapter"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = manager.Enqueue(ctx, []int{chapterID, chapterID}); err != nil {
		t.Fatal(err)
	}
	status, err := manager.Status(ctx)
	if err != nil || status.State != "STOPPED" || len(status.Queue) != 1 {
		t.Fatal(status, err)
	}
	if err = manager.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		chapter, err := database.Chapter(ctx, chapterID)
		if err != nil {
			t.Fatal(err)
		}
		if chapter.Downloaded {
			if chapter.CBZ != ArchivePath(adapter.DisplayName(), "A/B", "01") {
				t.Fatal("unexpected archive path")
			}
			if _, _, err = cbz.Read(dir, chapter.CBZ, 0); err != nil {
				t.Fatal(err)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("worker did not complete")
		}
		time.Sleep(10 * time.Millisecond)
	}
	manager.Stop()
	status, err = manager.Status(ctx)
	if err != nil || status.State != "STOPPED" || len(status.Queue) != 0 {
		t.Fatal(status, err)
	}
}
