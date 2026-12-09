package graphql

import (
	"fmt"
	g "github.com/graphql-go/graphql"
	"suwayomi-go/internal/db"
	"suwayomi-go/internal/download"
)

func (s *Server) nested(parent, field string, p g.ResolveParams) (any, error) {
	ctx := p.Context
	switch v := p.Source.(type) {
	case map[string]any:
		return v[field], nil
	case map[string]string:
		return v[field], nil
	case db.Manga:
		switch field {
		case "source":
			return sourceView(s.Sources.Get(v.SourceID)), nil
		case "categories":
			return s.categoriesFor(p, v.ID)
		case "chapters":
			return s.chapterList(p, v.ID)
		case "unreadCount", "downloadedCount", "lastReadChapter", "firstUnreadChapter":
			stats, e := s.summary(ctx, v.ID)
			if e != nil {
				return nil, e
			}
			if field == "unreadCount" {
				return stats.unread, nil
			}
			if field == "downloadedCount" {
				return stats.downloaded, nil
			}
			if field == "firstUnreadChapter" && stats.first != nil {
				return *stats.first, nil
			}
			if field == "lastReadChapter" && stats.last != nil {
				return *stats.last, nil
			}
			return nil, nil
		}
		return map[string]any{"id": v.ID, "sourceId": v.SourceID, "url": v.URL, "title": v.Title, "thumbnailUrl": fmt.Sprintf("/api/v1/manga/%d/thumbnail", v.ID), "thumbnailUrlLastFetched": v.ThumbnailAt, "author": v.Author, "artist": v.Artist, "description": v.Description, "genre": append([]string{}, v.Genres...), "status": v.Status, "initialized": v.Initialized, "inLibrary": v.InLibrary}[field], nil
	case db.Chapter:
		if field == "manga" {
			items, err := s.mangas(ctx)
			if err != nil {
				return nil, err
			}
			for _, item := range items {
				if item.ID == v.MangaID {
					return item, nil
				}
			}
			return nil, nil
		}
		return map[string]any{"id": v.ID, "mangaId": v.MangaID, "url": v.URL, "name": v.Name, "sourceOrder": v.Order, "chapterNumber": v.Number, "scanlator": v.Scanlator, "uploadDate": v.Uploaded, "fetchedAt": v.Fetched, "lastReadAt": v.LastRead, "lastPageRead": v.LastPage, "pageCount": v.PageCount, "isRead": v.Read, "isDownloaded": v.Downloaded}[field], nil
	case db.Category:
		if field == "mangas" {
			titles, e := s.mangas(ctx)
			if e != nil {
				return nil, e
			}
			members, e := s.members(ctx)
			if e != nil {
				return nil, e
			}
			out := []db.Manga{}
			for _, m := range titles {
				if m.InLibrary && (members[m.ID][v.ID] || v.Default && len(members[m.ID]) == 0) {
					out = append(out, m)
				}
			}
			return connection(out, p.Args), nil
		}
		return map[string]any{"id": v.ID, "name": v.Name, "order": v.Order, "default": v.Default, "isDefaultCategory": v.Default}[field], nil
	case download.Status:
		if field == "state" {
			return v.State, nil
		}
		return v.Queue, nil
	case download.Entry:
		switch field {
		case "chapter":
			return s.DB.Chapter(ctx, v.ChapterID)
		case "state":
			return v.State, nil
		case "error":
			return v.Error, nil
		}
	}
	return nil, nil
}
func (s *Server) categoriesFor(p g.ResolveParams, manga int) (any, error) {
	items, e := s.DB.Categories(p.Context)
	if e != nil {
		return nil, e
	}
	members, e := s.members(p.Context)
	if e != nil {
		return nil, e
	}
	out := []db.Category{}
	for _, v := range items {
		if members[manga][v.ID] || v.Default && len(members[manga]) == 0 {
			out = append(out, v)
		}
	}
	return connection(out, nil), nil
}
