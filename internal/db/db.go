package db

import (
	"context"
	"database/sql"
	"encoding/json"
	_ "modernc.org/sqlite"
	"net/url"
	"path/filepath"
	"time"
)

type DB struct{ *sql.DB }
type Manga struct {
	ID                                                                   int
	SourceID, URL, Title, Thumbnail, Author, Artist, Description, Status string
	Genres                                                               []string
	ThumbnailAt                                                          int64
	InLibrary, Initialized                                               bool
}
type Chapter struct {
	ID, MangaID, Order, LastPage, PageCount int
	URL, Name, Scanlator, CBZ               string
	Number                                  float64
	Uploaded, Fetched, LastRead             int64
	Read, Downloaded                        bool
}
type Category struct {
	ID      int
	Name    string
	Order   int
	Default bool
}
type Page struct {
	ImageURL string
	Headers  map[string]string
	Meta     map[string]string
}

func Open(path string) (*DB, error) {
	abs, e := filepath.Abs(path)
	if e != nil {
		return nil, e
	}
	u := url.URL{Scheme: "file", Path: abs, RawQuery: "_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-16000)"}
	conn, e := sql.Open("sqlite", u.String())
	if e != nil {
		return nil, e
	}
	conn.SetMaxOpenConns(1)
	if _, e = conn.Exec(schema); e != nil {
		conn.Close()
		return nil, e
	}
	return &DB{conn}, nil
}

const schema = `BEGIN;
CREATE TABLE IF NOT EXISTS categories(id INTEGER PRIMARY KEY,name TEXT NOT NULL,sort_order INTEGER NOT NULL,is_default INTEGER NOT NULL);
INSERT OR IGNORE INTO categories VALUES(0,'Default',0,1);
CREATE TABLE IF NOT EXISTS mangas(id INTEGER PRIMARY KEY,source_id TEXT NOT NULL,url TEXT NOT NULL,title TEXT NOT NULL,thumbnail_url TEXT NOT NULL DEFAULT '',thumbnail_last_fetched INTEGER NOT NULL DEFAULT 0,author TEXT NOT NULL DEFAULT '',artist TEXT NOT NULL DEFAULT '',description TEXT NOT NULL DEFAULT '',genre_json TEXT NOT NULL DEFAULT '[]',status TEXT NOT NULL DEFAULT 'UNKNOWN',in_library INTEGER NOT NULL DEFAULT 0,initialized INTEGER NOT NULL DEFAULT 0,created_at INTEGER NOT NULL,updated_at INTEGER NOT NULL,UNIQUE(source_id,url));
CREATE TABLE IF NOT EXISTS manga_categories(manga_id INTEGER NOT NULL REFERENCES mangas ON DELETE CASCADE,category_id INTEGER NOT NULL REFERENCES categories ON DELETE CASCADE,PRIMARY KEY(manga_id,category_id));
CREATE TABLE IF NOT EXISTS chapters(id INTEGER PRIMARY KEY,manga_id INTEGER NOT NULL REFERENCES mangas ON DELETE CASCADE,url TEXT NOT NULL,name TEXT NOT NULL,source_order INTEGER NOT NULL,chapter_number REAL NOT NULL,scanlator TEXT NOT NULL DEFAULT '',upload_date INTEGER NOT NULL DEFAULT 0,fetched_at INTEGER NOT NULL,is_read INTEGER NOT NULL DEFAULT 0,is_downloaded INTEGER NOT NULL DEFAULT 0,last_page_read INTEGER NOT NULL DEFAULT 0,last_read_at INTEGER NOT NULL DEFAULT 0,page_count INTEGER NOT NULL DEFAULT 0,cbz_path TEXT NOT NULL DEFAULT '',UNIQUE(manga_id,url));
CREATE INDEX IF NOT EXISTS chapters_order ON chapters(manga_id,source_order);
CREATE INDEX IF NOT EXISTS chapters_downloads ON chapters(is_downloaded,last_read_at);
CREATE INDEX IF NOT EXISTS chapters_fetched ON chapters(fetched_at);
CREATE TABLE IF NOT EXISTS chapter_pages(chapter_id INTEGER NOT NULL REFERENCES chapters ON DELETE CASCADE,page_index INTEGER NOT NULL,image_url TEXT NOT NULL,headers_json TEXT NOT NULL,meta_json TEXT NOT NULL,PRIMARY KEY(chapter_id,page_index));
CREATE TABLE IF NOT EXISTS download_queue(chapter_id INTEGER PRIMARY KEY REFERENCES chapters ON DELETE CASCADE,state TEXT NOT NULL,error TEXT NOT NULL DEFAULT '',created_at INTEGER NOT NULL);
PRAGMA user_version=1;
COMMIT;`

type scanner interface{ Scan(...any) error }
type Executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

const mangaColumns = `id,source_id,url,title,thumbnail_url,thumbnail_last_fetched,author,artist,description,genre_json,status,in_library,initialized`
const chapterColumns = `id,manga_id,url,name,source_order,chapter_number,scanlator,upload_date,fetched_at,is_read,is_downloaded,last_page_read,last_read_at,page_count,cbz_path`

func scanManga(r scanner) (Manga, error) {
	var m Manga
	var g string
	e := r.Scan(&m.ID, &m.SourceID, &m.URL, &m.Title, &m.Thumbnail, &m.ThumbnailAt, &m.Author, &m.Artist, &m.Description, &g, &m.Status, &m.InLibrary, &m.Initialized)
	if e == nil {
		e = json.Unmarshal([]byte(g), &m.Genres)
	}
	return m, e
}
func scanChapter(r scanner) (Chapter, error) {
	var c Chapter
	e := r.Scan(&c.ID, &c.MangaID, &c.URL, &c.Name, &c.Order, &c.Number, &c.Scanlator, &c.Uploaded, &c.Fetched, &c.Read, &c.Downloaded, &c.LastPage, &c.LastRead, &c.PageCount, &c.CBZ)
	return c, e
}
func (d *DB) Manga(ctx context.Context, id int) (Manga, error) {
	return scanManga(d.QueryRowContext(ctx, "SELECT "+mangaColumns+" FROM mangas WHERE id=?", id))
}
func (d *DB) Chapter(ctx context.Context, id int) (Chapter, error) {
	return scanChapter(d.QueryRowContext(ctx, "SELECT "+chapterColumns+" FROM chapters WHERE id=?", id))
}
func (d *DB) ChapterAt(ctx context.Context, manga, index int) (Chapter, error) {
	return scanChapter(d.QueryRowContext(ctx, "SELECT "+chapterColumns+" FROM chapters WHERE manga_id=? AND source_order=? ORDER BY id DESC LIMIT 1", manga, index))
}
func (d *DB) Mangas(ctx context.Context) ([]Manga, error) {
	rows, e := d.QueryContext(ctx, "SELECT "+mangaColumns+" FROM mangas ORDER BY id")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	result := []Manga{}
	for rows.Next() {
		m, e := scanManga(rows)
		if e != nil {
			return nil, e
		}
		result = append(result, m)
	}
	return result, rows.Err()
}
func (d *DB) Chapters(ctx context.Context, manga int) ([]Chapter, error) {
	query := "SELECT " + chapterColumns + " FROM chapters"
	args := []any{}
	if manga > 0 {
		query += " WHERE manga_id=?"
		args = append(args, manga)
	}
	rows, e := d.QueryContext(ctx, query+" ORDER BY source_order DESC,id DESC", args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	result := []Chapter{}
	for rows.Next() {
		c, e := scanChapter(rows)
		if e != nil {
			return nil, e
		}
		result = append(result, c)
	}
	return result, rows.Err()
}
func (d *DB) Categories(ctx context.Context) ([]Category, error) {
	rows, e := d.QueryContext(ctx, "SELECT id,name,sort_order,is_default FROM categories ORDER BY sort_order,id")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	result := []Category{}
	for rows.Next() {
		var c Category
		if e = rows.Scan(&c.ID, &c.Name, &c.Order, &c.Default); e != nil {
			return nil, e
		}
		result = append(result, c)
	}
	return result, rows.Err()
}
func (d *DB) Memberships(ctx context.Context) (map[int]map[int]bool, error) {
	rows, e := d.QueryContext(ctx, "SELECT manga_id,category_id FROM manga_categories")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	result := map[int]map[int]bool{}
	for rows.Next() {
		var m, c int
		if e = rows.Scan(&m, &c); e != nil {
			return nil, e
		}
		if result[m] == nil {
			result[m] = map[int]bool{}
		}
		result[m][c] = true
	}
	return result, rows.Err()
}
func PutManga(ctx context.Context, x Executor, m Manga, imported bool) (int, error) {
	genres, e := json.Marshal(m.Genres)
	if e != nil {
		return 0, e
	}
	if m.Status == "" {
		m.Status = "UNKNOWN"
	}
	var id int
	update := `title=excluded.title,thumbnail_url=CASE WHEN excluded.thumbnail_url='' THEN mangas.thumbnail_url ELSE excluded.thumbnail_url END,updated_at=excluded.updated_at`
	if m.Initialized || imported {
		update += `,author=excluded.author,artist=excluded.artist,description=excluded.description,genre_json=excluded.genre_json,status=excluded.status,initialized=excluded.initialized,thumbnail_last_fetched=excluded.thumbnail_last_fetched`
	}
	if imported {
		update += `,in_library=excluded.in_library`
	}
	var preferred any
	if m.ID > 0 {
		preferred = m.ID
	}
	now := time.Now().Unix()
	e = x.QueryRowContext(ctx, `INSERT INTO mangas(`+mangaColumns+`,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(source_id,url) DO UPDATE SET `+update+` RETURNING id`, preferred, m.SourceID, m.URL, m.Title, m.Thumbnail, m.ThumbnailAt, m.Author, m.Artist, m.Description, string(genres), m.Status, m.InLibrary, m.Initialized, now, now).Scan(&id)
	return id, e
}
func PutChapter(ctx context.Context, x Executor, c Chapter, imported bool) (int, error) {
	update := `name=excluded.name,source_order=excluded.source_order,chapter_number=excluded.chapter_number,scanlator=excluded.scanlator,upload_date=excluded.upload_date`
	if imported {
		update += `,fetched_at=excluded.fetched_at,is_read=excluded.is_read,last_page_read=excluded.last_page_read,last_read_at=excluded.last_read_at,page_count=CASE WHEN chapters.cbz_path='' THEN excluded.page_count ELSE chapters.page_count END`
	}
	var preferred any
	if c.ID > 0 {
		preferred = c.ID
	}
	if c.Fetched == 0 && !imported {
		c.Fetched = time.Now().Unix()
	}
	var id int
	e := x.QueryRowContext(ctx, `INSERT INTO chapters(`+chapterColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(manga_id,url) DO UPDATE SET `+update+` RETURNING id`, preferred, c.MangaID, c.URL, c.Name, c.Order, c.Number, c.Scanlator, c.Uploaded, c.Fetched, c.Read, c.Downloaded, c.LastPage, c.LastRead, c.PageCount, c.CBZ).Scan(&id)
	return id, e
}
func (d *DB) Pages(ctx context.Context, id int) ([]Page, error) {
	rows, e := d.QueryContext(ctx, "SELECT image_url,headers_json,meta_json FROM chapter_pages WHERE chapter_id=? ORDER BY page_index", id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	result := []Page{}
	for rows.Next() {
		var p Page
		var h, m string
		if e = rows.Scan(&p.ImageURL, &h, &m); e != nil {
			return nil, e
		}
		if e = json.Unmarshal([]byte(h), &p.Headers); e != nil {
			return nil, e
		}
		if e = json.Unmarshal([]byte(m), &p.Meta); e != nil {
			return nil, e
		}
		result = append(result, p)
	}
	return result, rows.Err()
}
func (d *DB) SavePages(ctx context.Context, id int, pages []Page) error {
	tx, e := d.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if _, e = tx.ExecContext(ctx, "DELETE FROM chapter_pages WHERE chapter_id=?", id); e != nil {
		return e
	}
	for i, p := range pages {
		h, _ := json.Marshal(p.Headers)
		m, _ := json.Marshal(p.Meta)
		if _, e = tx.ExecContext(ctx, "INSERT INTO chapter_pages VALUES(?,?,?,?,?)", id, i, p.ImageURL, string(h), string(m)); e != nil {
			return e
		}
	}
	if _, e = tx.ExecContext(ctx, "UPDATE chapters SET page_count=? WHERE id=? AND cbz_path=''", len(pages), id); e != nil {
		return e
	}
	return tx.Commit()
}
