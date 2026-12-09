package graphql

import (
	"context"
	"suwayomi-go/internal/db"
	"sync"
)

type memoKey struct{}
type memoValue[T any] struct {
	once  sync.Once
	value T
	err   error
}

func (m *memoValue[T]) get(load func() (T, error)) (T, error) {
	m.once.Do(func() { m.value, m.err = load() })
	return m.value, m.err
}

type chapterSummary struct {
	unread, downloaded int
	first, last        *db.Chapter
}
type requestMemo struct {
	mangas    memoValue[[]db.Manga]
	members   memoValue[map[int]map[int]bool]
	summaries memoValue[map[int]chapterSummary]
}

func memo(ctx context.Context) *requestMemo {
	if m, ok := ctx.Value(memoKey{}).(*requestMemo); ok {
		return m
	}
	return &requestMemo{}
}
func (s *Server) mangas(ctx context.Context) ([]db.Manga, error) {
	return memo(ctx).mangas.get(func() ([]db.Manga, error) { return s.DB.Mangas(ctx) })
}
func (s *Server) members(ctx context.Context) (map[int]map[int]bool, error) {
	return memo(ctx).members.get(func() (map[int]map[int]bool, error) { return s.DB.Memberships(ctx) })
}
func (s *Server) summary(ctx context.Context, id int) (chapterSummary, error) {
	all, err := memo(ctx).summaries.get(func() (map[int]chapterSummary, error) {
		chapters, err := s.DB.Chapters(ctx, 0)
		if err != nil {
			return nil, err
		}
		out := make(map[int]chapterSummary)
		for _, c := range chapters {
			v := out[c.MangaID]
			if !c.Read {
				v.unread++
				v.first = &c
			}
			if c.Downloaded {
				v.downloaded++
			}
			if c.LastRead > 0 && (v.last == nil || c.LastRead > v.last.LastRead) {
				v.last = &c
			}
			out[c.MangaID] = v
		}
		return out, nil
	})
	return all[id], err
}
