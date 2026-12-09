package graphql

import (
	"database/sql"
	"errors"
	"fmt"
	g "github.com/graphql-go/graphql"
	"strings"
	"suwayomi-go/internal/cbz"
	"suwayomi-go/internal/db"
	"suwayomi-go/internal/source"
	"time"
)

func (s *Server) mutate(field string, p g.ResolveParams) (any, error) {
	ctx := p.Context
	in := object(p.Args["input"])
	patch := object(in["patch"])
	id := integer(in["id"])
	switch field {
	case "stopDownloader":
		s.Downloads.Stop()
		status, err := s.Downloads.Status(ctx)
		return map[string]any{"downloadStatus": status}, err
	case "createCategory", "updateCategory", "deleteCategory":
		name := strings.TrimSpace(text(in["name"]))
		if field != "createCategory" && id < 1 || field != "deleteCategory" && (name == "" || len([]rune(name)) > 100) {
			return nil, apiError{"Invalid category", "BAD_USER_INPUT"}
		}
		var err error
		switch field {
		case "createCategory":
			err = s.DB.QueryRowContext(ctx, `INSERT INTO categories(name,sort_order,is_default) VALUES(?,(SELECT coalesce(max(sort_order),0)+1 FROM categories),0) RETURNING id`, name).Scan(&id)
		case "updateCategory":
			err = s.DB.QueryRowContext(ctx, `UPDATE categories SET name=? WHERE id=? AND is_default=0 RETURNING id`, name, id).Scan(&id)
		case "deleteCategory":
			err = s.DB.QueryRowContext(ctx, `DELETE FROM categories WHERE id=? AND is_default=0 RETURNING id`, id).Scan(&id)
		}
		if errors.Is(err, sql.ErrNoRows) {
			return nil, apiError{"Category not found", "NOT_FOUND"}
		}
		return map[string]any{"id": id}, err
	case "login":
		return s.Auth.Login(text(in["username"]), text(in["password"]))
	case "refreshToken":
		return s.Auth.Refresh(text(in["refreshToken"]))
	case "fetchExtensions":
		return map[string]any{"extensions": s.extensions()}, nil
	case "addExtensionStore", "removeExtensionStore":
		return nil, readonly
	case "updateExtension":
		for _, ext := range s.extensions() {
			if ext["id"] == in["id"] {
				if boolean(patch["uninstall"]) {
					return nil, readonly
				}
				return map[string]any{"extension": ext}, nil
			}
		}
		return nil, readonly
	case "startDownloader", "enqueueChapterDownloads":
		var e error
		if field == "startDownloader" {
			e = s.Downloads.Start()
		} else {
			e = s.Downloads.Enqueue(ctx, integers(in["ids"]))
		}
		if e != nil {
			return nil, e
		}
		status, e := s.Downloads.Status(ctx)
		return map[string]any{"downloadStatus": status}, e
	case "updateChapter":
		page := patch["lastPageRead"]
		if n, ok := page.(int); ok && n < 0 {
			return nil, apiError{"Invalid page index", "BAD_USER_INPUT"}
		}
		result, e := s.DB.ExecContext(ctx, `UPDATE chapters SET last_page_read=COALESCE(?,last_page_read),is_read=COALESCE(?,is_read),last_read_at=CASE WHEN ? IS NOT NULL OR ? IS NOT NULL THEN ? ELSE last_read_at END WHERE id=?`, page, patch["isRead"], page, patch["isRead"], time.Now().Unix(), id)
		if e != nil {
			return nil, e
		}
		if n, _ := result.RowsAffected(); n == 0 {
			return nil, missingChapter
		}
		c, e := s.DB.Chapter(ctx, id)
		return map[string]any{"chapter": c}, e
	case "updateManga":
		if _, e := s.DB.ExecContext(ctx, "UPDATE mangas SET in_library=COALESCE(?,in_library),updated_at=? WHERE id=?", patch["inLibrary"], time.Now().Unix(), id); e != nil {
			return nil, e
		}
		m, e := s.DB.Manga(ctx, id)
		return map[string]any{"manga": m}, e
	case "updateMangaCategories":
		tx, e := s.DB.BeginTx(ctx, nil)
		if e != nil {
			return nil, e
		}
		defer tx.Rollback()
		for _, category := range integers(patch["removeFromCategories"]) {
			if _, e = tx.ExecContext(ctx, "DELETE FROM manga_categories WHERE manga_id=? AND category_id=?", id, category); e != nil {
				return nil, e
			}
		}
		for _, category := range integers(patch["addToCategories"]) {
			if _, e = tx.ExecContext(ctx, "INSERT INTO manga_categories VALUES(?,?) ON CONFLICT DO NOTHING", id, category); e != nil {
				return nil, e
			}
		}
		if e = tx.Commit(); e != nil {
			return nil, e
		}
		m, e := s.DB.Manga(ctx, id)
		return map[string]any{"manga": m}, e
	case "fetchChapterPages":
		c, e := s.DB.Chapter(ctx, integer(in["chapterId"]))
		if errors.Is(e, sql.ErrNoRows) {
			return nil, missingChapter
		}
		if e != nil {
			return nil, e
		}
		n := 0
		if c.CBZ != "" {
			n, e = cbz.Count(s.Downloads.Dir, c.CBZ)
		}
		if n == 0 || e != nil {
			m, e := s.DB.Manga(ctx, c.MangaID)
			if e != nil {
				return nil, e
			}
			pages, e := s.Downloads.PageList(ctx, c, s.Sources.Get(m.SourceID))
			if e != nil {
				return nil, e
			}
			n = len(pages)
		}
		urls := make([]string, n)
		for i := range urls {
			urls[i] = fmt.Sprintf("/api/v1/manga/%d/chapter/%d/page/%d", c.MangaID, c.Order, i)
		}
		if s.PrefetchChapter != nil && ctx.Err() == nil {
			s.PrefetchChapter(c.ID, max(0, c.LastPage), n)
		}
		return map[string]any{"chapter": c, "pages": urls}, nil
	case "fetchSourceManga":
		return s.browse(p, in)
	case "fetchMangaAndChapters":
		return s.refreshManga(p, in)
	}
	return nil, nil
}

func (s *Server) browse(p g.ResolveParams, in map[string]any) (any, error) {
	ctx := p.Context
	adapter := s.Sources.Get(text(in["source"]))
	if adapter == nil {
		return nil, source.ErrUnavailable
	}
	page := integer(in["page"])
	if page < 1 || page > 100000 {
		return nil, apiError{"Invalid source page", "BAD_USER_INPUT"}
	}
	var result *source.MangaPage
	var e error
	switch in["type"] {
	case "POPULAR":
		result, e = adapter.Popular(ctx, page)
	case "LATEST":
		result, e = adapter.Latest(ctx, page)
	case "SEARCH":
		result, e = adapter.Search(ctx, page, text(in["query"]))
	}
	if e != nil {
		return nil, e
	}
	if result == nil {
		return nil, source.ErrUnavailable
	}
	ids := []int{}
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	for _, m := range result.Mangas {
		m.SourceID = adapter.ID()
		id, e := db.PutManga(ctx, tx, m, false)
		if e != nil {
			return nil, e
		}
		ids = append(ids, id)
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	list := []db.Manga{}
	for _, id := range ids {
		m, e := s.DB.Manga(ctx, id)
		if e != nil {
			return nil, e
		}
		list = append(list, m)
	}
	return map[string]any{"mangas": list, "hasNextPage": result.HasNextPage}, nil
}

func (s *Server) refreshManga(p g.ResolveParams, in map[string]any) (any, error) {
	ctx := p.Context
	m, e := s.DB.Manga(ctx, integer(in["id"]))
	if e != nil {
		return nil, e
	}
	adapter := s.Sources.Get(m.SourceID)
	if adapter == nil {
		return nil, source.ErrUnavailable
	}
	var details *source.MangaDetails
	var chapters []source.ChapterInfo
	if in["fetchManga"] != false {
		details, e = adapter.MangaDetails(ctx, m.URL)
		if e != nil {
			return nil, e
		}
	}
	if in["fetchChapters"] != false {
		chapters, e = adapter.ChapterList(ctx, m.URL)
		if e != nil {
			return nil, e
		}
	}
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	if details != nil {
		details.SourceID = m.SourceID
		details.URL = m.URL
		details.Initialized = true
		if _, e = db.PutManga(ctx, tx, *details, false); e != nil {
			return nil, e
		}
	}
	for _, c := range chapters {
		c.MangaID = m.ID
		if _, e = db.PutChapter(ctx, tx, c, false); e != nil {
			return nil, e
		}
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	m, e = s.DB.Manga(ctx, m.ID)
	return map[string]any{"manga": m}, e
}
