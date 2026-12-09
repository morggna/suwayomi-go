package download

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"suwayomi-go/internal/cbz"
	"suwayomi-go/internal/db"
	"suwayomi-go/internal/source"
)

type Entry struct {
	ChapterID    int
	State, Error string
}
type Status struct {
	State string
	Queue []Entry
}
type Manager struct {
	DB      *db.DB
	Sources *source.Registry
	Dir     string
	mu      sync.Mutex
	cancel  context.CancelFunc
	workers sync.WaitGroup
	pages   singleflight.Group
}

func (m *Manager) Start() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		return nil
	}
	if _, e := m.DB.Exec(`UPDATE download_queue SET state='QUEUED',error='' WHERE state='DOWNLOADING'`); e != nil {
		return e
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	for range 2 {
		m.workers.Add(1)
		go func() { defer m.workers.Done(); m.work(ctx) }()
	}
	return nil
}
func (m *Manager) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		m.cancel()
		m.workers.Wait()
		m.cancel = nil
	}
}
func (m *Manager) Enqueue(ctx context.Context, ids []int) error {
	tx, e := m.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	for _, id := range ids {
		var downloaded bool
		if e = tx.QueryRowContext(ctx, "SELECT is_downloaded FROM chapters WHERE id=?", id).Scan(&downloaded); e != nil {
			return e
		}
		if downloaded {
			continue
		}
		if _, e = tx.ExecContext(ctx, `INSERT INTO download_queue VALUES(?,'QUEUED','',?) ON CONFLICT(chapter_id) DO UPDATE SET state='QUEUED',error='' WHERE state='ERROR'`, id, time.Now().Unix()); e != nil {
			return e
		}
	}
	return tx.Commit()
}
func (m *Manager) Status(ctx context.Context) (Status, error) {
	m.mu.Lock()
	running := m.cancel != nil
	m.mu.Unlock()
	s := Status{State: "STOPPED", Queue: []Entry{}}
	if running {
		s.State = "STARTED"
	}
	rows, e := m.DB.QueryContext(ctx, `SELECT chapter_id,state,error FROM download_queue ORDER BY created_at,chapter_id`)
	if e != nil {
		return s, e
	}
	defer rows.Close()
	for rows.Next() {
		var v Entry
		if e = rows.Scan(&v.ChapterID, &v.State, &v.Error); e != nil {
			return s, e
		}
		s.Queue = append(s.Queue, v)
	}
	return s, rows.Err()
}

func (m *Manager) work(ctx context.Context) {
	for ctx.Err() == nil {
		var id int
		e := m.DB.QueryRowContext(ctx, `UPDATE download_queue SET state='DOWNLOADING' WHERE chapter_id=(SELECT chapter_id FROM download_queue WHERE state='QUEUED' ORDER BY created_at,chapter_id LIMIT 1) RETURNING chapter_id`).Scan(&id)
		if e != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
				continue
			}
		}
		if e = m.download(ctx, id); e != nil {
			state, message := "ERROR", "Chapter download failed"
			if errors.Is(e, source.ErrUnavailable) {
				message = e.Error()
			}
			if ctx.Err() != nil {
				state, message = "QUEUED", ""
			}
			m.DB.Exec(`UPDATE download_queue SET state=?,error=? WHERE chapter_id=?`, state, message, id)
		}
	}
}
func (m *Manager) PageList(ctx context.Context, c db.Chapter, s source.Source) ([]db.Page, error) {
	pages, e := m.DB.Pages(ctx, c.ID)
	if e != nil || len(pages) > 0 {
		return pages, e
	}
	if s == nil {
		return nil, source.ErrUnavailable
	}
	result := m.pages.DoChan(fmt.Sprint(c.ID), func() (any, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		pages, err := m.DB.Pages(ctx, c.ID)
		if err != nil || len(pages) > 0 {
			return pages, err
		}
		pages, err = s.PageList(ctx, c.URL)
		if err != nil {
			return nil, err
		}
		if len(pages) == 0 {
			return nil, errors.New("chapter has no pages")
		}
		return pages, m.DB.SavePages(ctx, c.ID, pages)
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case out := <-result:
		if out.Err != nil {
			return nil, out.Err
		}
		return out.Val.([]db.Page), nil
	}
}
func sanitize(s string) string {
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`<>:"/\|?*`, r) || r < 32 {
			return '_'
		}
		return r
	}, s)
	s = strings.Trim(s, " .")
	if s == "" {
		return "_"
	}
	return s
}
func ArchivePath(display, title, chapter string) string {
	return filepath.Join(sanitize(display), sanitize(title), sanitize(chapter)+".cbz")
}

// Reserve before writing so concurrent chapter jobs cannot share an archive path.
// Keep the reservation across retries, including a crash after publishing the CBZ.
func (m *Manager) reserveArchive(ctx context.Context, chapterID int, base string) (string, bool, error) {
	root, err := os.OpenRoot(m.Dir)
	if err != nil {
		return "", false, err
	}
	defer root.Close()
	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", false, err
	}
	defer tx.Rollback()
	var previous string
	if err = tx.QueryRowContext(ctx, "SELECT cbz_path FROM chapters WHERE id=?", chapterID).Scan(&previous); err != nil {
		return "", false, err
	}
	for attempt := 0; attempt < 1000; attempt++ {
		candidate := base
		if attempt == 0 && previous != "" {
			candidate = previous
		} else if attempt > 0 {
			suffix := fmt.Sprintf(" [ch%d]", chapterID)
			if attempt > 1 {
				suffix = fmt.Sprintf(" [ch%d-%d]", chapterID, attempt)
			}
			candidate = strings.TrimSuffix(base, ".cbz") + suffix + ".cbz"
		}
		var owner int
		err = tx.QueryRowContext(ctx, "SELECT id FROM chapters WHERE cbz_path=? AND id<>? LIMIT 1", candidate, chapterID).Scan(&owner)
		if err == nil {
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", false, err
		}
		if candidate != previous {
			_, err = root.Lstat(candidate)
			if err == nil {
				continue
			}
			if !errors.Is(err, os.ErrNotExist) {
				return "", false, err
			}
		}
		if _, err = tx.ExecContext(ctx, "UPDATE chapters SET cbz_path=? WHERE id=?", candidate, chapterID); err != nil {
			return "", false, err
		}
		return candidate, candidate == previous, tx.Commit()
	}
	return "", false, errors.New("cannot reserve a unique chapter archive path")
}

func (m *Manager) download(ctx context.Context, id int) error {
	c, e := m.DB.Chapter(ctx, id)
	if e != nil {
		return e
	}
	title, e := m.DB.Manga(ctx, c.MangaID)
	if e != nil {
		return e
	}
	s := m.Sources.Get(title.SourceID)
	if s == nil {
		return source.ErrUnavailable
	}
	path := ArchivePath(s.DisplayName(), title.Title, c.Name)
	if s.ID() == "0" {
		path = filepath.Join("Local source", c.URL)
	}
	if s.ID() != "0" {
		var previouslyOwned bool
		path, previouslyOwned, e = m.reserveArchive(ctx, id, path)
		if e != nil {
			return e
		}
		count, err := cbz.Count(m.Dir, path)
		if !previouslyOwned || err != nil || count == 0 {
			pages, err := m.PageList(ctx, c, s)
			if err != nil {
				return err
			}
			if err := cbz.Write(m.Dir, path, len(pages), func(i int) ([]byte, string, error) { return s.FetchImage(ctx, pages[i]) }); err != nil {
				if errors.Is(err, os.ErrExist) {
					if _, clearErr := m.DB.Exec("UPDATE chapters SET cbz_path='' WHERE id=? AND cbz_path=? AND is_downloaded=0", id, path); clearErr != nil {
						return clearErr
					}
				}
				return err
			}
		}
	}
	count, e := cbz.Count(m.Dir, path)
	if e != nil || count == 0 {
		return fmt.Errorf("invalid chapter archive")
	}
	tx, e := m.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	result, e := tx.ExecContext(ctx, `UPDATE chapters SET is_downloaded=1,cbz_path=?,page_count=? WHERE id=? AND NOT EXISTS (SELECT 1 FROM chapters WHERE cbz_path=? AND id<>?)`, path, count, id, path, id)
	if e != nil {
		return e
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.New("chapter archive path is already assigned")
	}
	if _, e = tx.ExecContext(ctx, "DELETE FROM download_queue WHERE chapter_id=?", id); e != nil {
		return e
	}
	return tx.Commit()
}

// ReconcileDownloads only opens archive files for reading.
func ReconcileDownloads(ctx context.Context, d *db.DB, dir string) (int, error) {
	titles, e := d.Mangas(ctx)
	if e != nil {
		return 0, e
	}
	r := source.NewRegistry()
	source.Builtins(r, dir)
	type match struct {
		id, count int
		path      string
	}
	var matches []match
	seen := map[string]int{}
	for _, title := range titles {
		s := r.Get(title.SourceID)
		if s == nil {
			continue
		}
		chapters, e := d.Chapters(ctx, title.ID)
		if e != nil {
			return 0, e
		}
		for _, c := range chapters {
			path := ArchivePath(s.DisplayName(), title.Title, c.Name)
			if s.ID() == "0" {
				path = filepath.Join("Local source", c.URL)
			}
			if c.CBZ != "" {
				path = c.CBZ
			}
			seen[path]++
			n, e := cbz.Count(dir, path)
			if e == nil && n > 0 {
				matches = append(matches, match{c.ID, n, path})
			}
		}
	}
	tx, e := d.BeginTx(ctx, nil)
	if e != nil {
		return 0, e
	}
	defer tx.Rollback()
	count := 0
	for _, v := range matches {
		if seen[v.path] > 1 {
			continue
		}
		result, e := tx.ExecContext(ctx, `UPDATE chapters SET is_downloaded=1,page_count=?,cbz_path=? WHERE id=? AND NOT EXISTS (SELECT 1 FROM chapters WHERE cbz_path=? AND id<>?)`, v.count, v.path, v.id, v.path, v.id)
		if e != nil {
			return 0, e
		}
		n, e := result.RowsAffected()
		if e != nil {
			return 0, e
		}
		count += int(n)
	}
	return count, tx.Commit()
}
