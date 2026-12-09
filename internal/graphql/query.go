package graphql

import (
	"encoding/base64"
	"sort"
	"strconv"

	g "github.com/graphql-go/graphql"
	"suwayomi-go/internal/db"
	"suwayomi-go/internal/source"
)

func connection[T any](items []T, args map[string]any) map[string]any {
	cursor := func(index int) string { return base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(index))) }
	start := max(0, integer(args["offset"]))
	if v := text(args["after"]); v != "" {
		b, e := base64.RawURLEncoding.DecodeString(v)
		n, parse := strconv.Atoi(string(b))
		if e == nil && parse == nil && n >= 0 && n < len(items) {
			start = n + 1
		} else {
			start = len(items)
		}
	}
	start = min(start, len(items))
	end := len(items)
	if n, ok := args["first"].(int); ok {
		end = start + min(max(0, n), end-start)
	}
	var first, last any
	if end > start {
		first, last = cursor(start), cursor(end-1)
	}
	return map[string]any{"nodes": items[start:end], "totalCount": len(items), "pageInfo": map[string]any{"startCursor": first, "endCursor": last, "hasNextPage": end < len(items), "hasPreviousPage": start > 0}}
}
func sourceView(s source.Source) map[string]any {
	if s == nil {
		return nil
	}
	return map[string]any{"id": s.ID(), "name": s.Name(), "lang": s.Lang(), "displayName": s.DisplayName(), "iconUrl": "/api/v1/extension/icon/" + s.PkgName(), "supportsLatest": s.SupportsLatest(), "isConfigurable": s.IsConfigurable(), "extension": extensionView(s)}
}
func extensionView(s source.Source) map[string]any {
	if s == nil || s.ID() == "0" {
		return nil
	}
	return map[string]any{"id": s.PkgName(), "pkgName": s.PkgName(), "name": s.Name(), "lang": s.Lang(), "versionName": s.Version(), "versionCodeLong": "1", "iconUrl": "/api/v1/extension/icon/" + s.PkgName(), "isInstalled": true, "hasUpdate": false, "isObsolete": false, "isNsfw": s.IsNsfw(), "repo": ""}
}
func (s *Server) extensions() []map[string]any {
	list := []map[string]any{}
	for _, v := range s.Sources.All() {
		if ext := extensionView(v); ext != nil {
			list = append(list, ext)
		}
	}
	return list
}

func (s *Server) query(field string, p g.ResolveParams) (any, error) {
	ctx, args := p.Context, p.Args
	switch field {
	case "manga":
		return s.DB.Manga(ctx, integer(args["id"]))
	case "chapter":
		return s.DB.Chapter(ctx, integer(args["id"]))
	case "source":
		return sourceView(s.Sources.Get(text(args["id"]))), nil
	case "sources":
		list := []map[string]any{}
		for _, v := range s.Sources.All() {
			list = append(list, sourceView(v))
		}
		return connection(list, args), nil
	case "extensions":
		return connection(s.extensions(), args), nil
	case "settings":
		return map[string]any{"extensionRepos": []string{}}, nil
	case "downloadStatus":
		return s.Downloads.Status(ctx)
	case "categories":
		list, e := s.DB.Categories(ctx)
		if e != nil {
			return nil, e
		}
		sort.SliceStable(list, func(i, j int) bool { return categoryLess(list[i], list[j], args["order"]) })
		return connection(list, args), nil
	case "mangas":
		items, e := s.mangas(ctx)
		if e != nil {
			return nil, e
		}
		cond := object(args["condition"])
		list := []db.Manga{}
		for _, m := range items {
			if matches(cond, "id", m.ID) && matches(cond, "inLibrary", m.InLibrary) && matches(cond, "sourceId", m.SourceID) {
				list = append(list, m)
			}
		}
		return connection(list, args), nil
	case "chapters":
		return s.chapterList(p, integer(object(args["condition"])["mangaId"]))
	}
	return nil, nil
}

func matches(m map[string]any, k string, v any) bool { return m[k] == nil || m[k] == v }
func categoryLess(a, b db.Category, order any) bool {
	list, _ := order.([]any)
	for _, o := range list {
		m := object(o)
		av, bv := a.Order, b.Order
		if m["by"] == "ID" {
			av, bv = a.ID, b.ID
		}
		if av != bv {
			return (av < bv) != (m["byType"] == "DESC")
		}
	}
	return a.Order < b.Order || a.Order == b.Order && a.ID < b.ID
}
func filterChapter(f map[string]any, c db.Chapter, library bool) bool {
	for _, x := range []struct {
		k string
		v bool
	}{{"inLibrary", library}, {"isDownloaded", c.Downloaded}, {"isRead", c.Read}} {
		if !matches(object(f[x.k]), "equalTo", x.v) {
			return false
		}
	}
	for _, x := range []struct {
		k string
		v int
	}{{"id", c.ID}, {"mangaId", c.MangaID}, {"lastPageRead", c.LastPage}} {
		m := object(f[x.k])
		if !matches(m, "equalTo", x.v) {
			return false
		}
		if n, ok := m["greaterThan"].(int); ok && x.v <= n {
			return false
		}
	}
	m := object(f["lastReadAt"])
	if m["isNull"] == true {
		return false
	}
	if !matches(m, "equalTo", strconv.FormatInt(c.LastRead, 10)) {
		return false
	}
	if raw, ok := m["greaterThan"].(string); ok {
		n, e := strconv.ParseInt(raw, 10, 64)
		if e != nil || c.LastRead <= n {
			return false
		}
	}
	if values, ok := m["notEqualToAll"].([]any); ok {
		for _, v := range values {
			if v == strconv.FormatInt(c.LastRead, 10) {
				return false
			}
		}
	}
	if groups, ok := f["and"].([]any); ok {
		for _, group := range groups {
			if !filterChapter(object(group), c, library) {
				return false
			}
		}
	}
	if groups, ok := f["or"].([]any); ok && len(groups) > 0 {
		match := false
		for _, group := range groups {
			if filterChapter(object(group), c, library) {
				match = true
				break
			}
		}
		if !match {
			return false
		}
	}
	return true
}
func chapterSortValue(c db.Chapter, by string) int64 {
	switch by {
	case "FETCHED_AT":
		return c.Fetched
	case "LAST_READ_AT":
		return c.LastRead
	case "SOURCE_ORDER":
		return int64(c.Order)
	default:
		return int64(c.ID)
	}
}
func (s *Server) chapterList(p g.ResolveParams, manga int) (any, error) {
	ctx, args := p.Context, p.Args
	list, e := s.DB.Chapters(ctx, manga)
	if e != nil {
		return nil, e
	}
	library := map[int]bool{}
	if args["filter"] != nil || object(args["condition"])["inLibrary"] != nil {
		items, e := s.mangas(ctx)
		if e != nil {
			return nil, e
		}
		for _, m := range items {
			library[m.ID] = m.InLibrary
		}
	}
	condition, filter := object(args["condition"]), object(args["filter"])
	out := []db.Chapter{}
	for _, c := range list {
		in := library[c.MangaID]
		if matches(condition, "id", c.ID) && matches(condition, "mangaId", c.MangaID) && matches(condition, "isRead", c.Read) && matches(condition, "isDownloaded", c.Downloaded) && matches(condition, "inLibrary", in) && filterChapter(filter, c, in) {
			out = append(out, c)
		}
	}
	order, _ := args["order"].([]any)
	if len(order) > 0 {
		sort.SliceStable(out, func(i, j int) bool {
			for _, o := range order {
				m := object(o)
				a, b := chapterSortValue(out[i], text(m["by"])), chapterSortValue(out[j], text(m["by"]))
				if a != b {
					return (a < b) != (m["byType"] == "DESC")
				}
			}
			return out[i].ID > out[j].ID
		})
	}
	return connection(out, args), nil
}
