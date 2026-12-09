package migrate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"suwayomi-go/internal/cbz"
	"suwayomi-go/internal/db"
	"suwayomi-go/internal/download"
	"suwayomi-go/internal/media"
)

type Result struct{ Categories, Mangas, Chapters, Matched int }
type Client struct {
	CacheDir                      string
	CoversImported, CoversSkipped int
	endpoint                      string
	token                         string
	http                          *http.Client
}

func New(origin string) (*Client, error) {
	u, e := url.Parse(origin)
	if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("invalid migration origin")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(u.Path, "/api/graphql") {
		u.Path += "/api/graphql"
	}
	return &Client{endpoint: u.String(), http: &http.Client{Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}
func (c *Client) query(ctx context.Context, query string, vars map[string]any, target any) error {
	b, e := json.Marshal(map[string]any{"query": query, "variables": vars})
	if e != nil {
		return e
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(b))
	if e != nil {
		return errors.New("invalid migration request")
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, e := c.http.Do(req)
	if e != nil {
		return errors.New("could not reach migration server")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("migration server HTTP %d", resp.StatusCode)
	}
	var result struct {
		Data   json.RawMessage
		Errors []json.RawMessage
	}
	if e = json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&result); e != nil || len(result.Errors) > 0 || len(result.Data) == 0 {
		return errors.New("migration GraphQL request failed")
	}
	if e = json.Unmarshal(result.Data, target); e != nil {
		return errors.New("migration response has unexpected fields")
	}
	return nil
}

type category struct {
	ID, Order         int
	Name              string
	IsDefaultCategory bool
}
type cursor struct {
	EndCursor   string
	HasNextPage bool
}
type manga struct {
	ID                                                                                 int
	SourceID, URL, Title, ThumbnailUrlLastFetched, Author, Artist, Description, Status string
	Genre                                                                              []string
	InLibrary, Initialized                                                             bool
	Categories                                                                         struct{ Nodes []category }
}
type chapter struct {
	ID, MangaID, SourceOrder, LastPageRead, PageCount       int
	URL, Name, Scanlator, UploadDate, FetchedAt, LastReadAt string
	ChapterNumber                                           float64
	IsRead                                                  bool
}

func number(s string) int64 { n, _ := strconv.ParseInt(s, 10, 64); return n }

// Run fetches the source records before the destination transaction begins.
func (c *Client) Run(ctx context.Context, d *db.DB, downloads, user, password string) (Result, error) {
	var out Result
	c.CoversImported, c.CoversSkipped = 0, 0
	if user != "" || password != "" {
		if !strings.HasPrefix(c.endpoint, "https://") {
			return out, errors.New("authenticated migration requires HTTPS")
		}
		var auth struct{ Login struct{ AccessToken string } }
		e := c.query(ctx, `mutation($input:LoginInput!){login(input:$input){accessToken}}`, map[string]any{"input": map[string]string{"username": user, "password": password}}, &auth)
		if e != nil || auth.Login.AccessToken == "" {
			return out, errors.New("migration login failed")
		}
		c.token = auth.Login.AccessToken
		defer func() { c.token = "" }()
	}
	var categories struct{ Categories struct{ Nodes []category } }
	if e := c.query(ctx, `{categories{nodes{id name order isDefaultCategory}}}`, nil, &categories); e != nil {
		return out, fmt.Errorf("categories: %w", e)
	}
	titles := []manga{}
	chapters := []chapter{}
	for after := ""; ; {
		var page struct {
			Mangas struct {
				Nodes    []manga
				PageInfo cursor
			}
		}
		e := c.query(ctx, `query($after:Cursor){mangas(condition:{inLibrary:true},first:100,after:$after){pageInfo{endCursor hasNextPage} nodes{id sourceId url title thumbnailUrlLastFetched author artist description genre status inLibrary initialized categories{nodes{id}}}}}`, variables(after), &page)
		if e != nil {
			return out, fmt.Errorf("library: %w", e)
		}
		titles = append(titles, page.Mangas.Nodes...)
		next, e := advance(after, page.Mangas.PageInfo)
		if e != nil {
			return out, e
		}
		if next == "" {
			break
		}
		after = next
	}
	for _, m := range titles {
		for after := ""; ; {
			var page struct {
				Chapters struct {
					Nodes    []chapter
					PageInfo cursor
				}
			}
			v := variables(after)
			v["id"] = m.ID
			e := c.query(ctx, `query($after:Cursor,$id:Int!){chapters(condition:{mangaId:$id},first:250,after:$after,order:[{by:ID,byType:ASC}]){pageInfo{endCursor hasNextPage} nodes{id mangaId url name sourceOrder chapterNumber scanlator uploadDate fetchedAt isRead lastPageRead lastReadAt pageCount}}}`, v, &page)
			if e != nil {
				return out, fmt.Errorf("chapters for manga %d: %w", m.ID, e)
			}
			chapters = append(chapters, page.Chapters.Nodes...)
			next, e := advance(after, page.Chapters.PageInfo)
			if e != nil {
				return out, e
			}
			if next == "" {
				break
			}
			after = next
		}
	}
	tx, e := d.BeginTx(ctx, nil)
	if e != nil {
		return out, e
	}
	defer tx.Rollback()
	for _, v := range categories.Categories.Nodes {
		if _, e = tx.ExecContext(ctx, `INSERT INTO categories VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name,sort_order=excluded.sort_order,is_default=excluded.is_default`, v.ID, v.Name, v.Order, v.IsDefaultCategory); e != nil {
			return out, e
		}
		out.Categories++
	}
	ids := map[int]int{}
	for _, v := range titles {
		id, e := db.PutManga(ctx, tx, db.Manga{ID: v.ID, SourceID: v.SourceID, URL: v.URL, Title: v.Title, ThumbnailAt: number(v.ThumbnailUrlLastFetched), Author: v.Author, Artist: v.Artist, Description: v.Description, Status: v.Status, Genres: v.Genre, InLibrary: v.InLibrary, Initialized: v.Initialized}, true)
		if e != nil {
			return out, e
		}
		ids[v.ID] = id
		out.Mangas++
		if _, e = tx.ExecContext(ctx, `DELETE FROM manga_categories WHERE manga_id=?`, id); e != nil {
			return out, e
		}
		for _, v := range v.Categories.Nodes {
			if _, e = tx.ExecContext(ctx, `INSERT INTO manga_categories VALUES(?,?)`, id, v.ID); e != nil {
				return out, e
			}
		}
	}
	for _, v := range chapters {
		parent, ok := ids[v.MangaID]
		if !ok {
			return out, errors.New("unexpected manga ID in chapter response")
		}
		_, e = db.PutChapter(ctx, tx, db.Chapter{ID: v.ID, MangaID: parent, URL: v.URL, Name: v.Name, Order: v.SourceOrder, Number: v.ChapterNumber, Scanlator: v.Scanlator, Uploaded: number(v.UploadDate), Fetched: number(v.FetchedAt), Read: v.IsRead, LastPage: v.LastPageRead, LastRead: number(v.LastReadAt), PageCount: v.PageCount}, true)
		if e != nil {
			return out, e
		}
		out.Chapters++
	}
	if e = tx.Commit(); e != nil {
		return out, e
	}
	out.Matched, e = download.ReconcileDownloads(ctx, d, downloads)
	if e == nil && c.CacheDir != "" {
		for _, title := range titles {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			if c.copyCover(ctx, title.ID, ids[title.ID]) == nil {
				c.CoversImported++
			} else {
				c.CoversSkipped++
			}
		}
	}
	return out, e
}

func (c *Client) copyCover(ctx context.Context, sourceID, localID int) error {
	u, err := url.Parse(c.endpoint)
	if err != nil {
		return err
	}
	u.Path = fmt.Sprintf("/api/v1/manga/%d/thumbnail", sourceID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	response, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return errors.New("cover unavailable")
	}
	b, err := io.ReadAll(io.LimitReader(response.Body, cbz.Limit+1))
	if err != nil {
		return err
	}
	return media.StoreImage(filepath.Join(c.CacheDir, "thumbnails", strconv.Itoa(localID)), b)
}
func variables(after string) map[string]any {
	m := map[string]any{}
	if after != "" {
		m["after"] = after
	}
	return m
}
func advance(after string, p cursor) (string, error) {
	if !p.HasNextPage {
		return "", nil
	}
	if p.EndCursor == "" || p.EndCursor == after {
		return "", errors.New("migration cursor did not advance")
	}
	return p.EndCursor, nil
}
