package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"os"
	"strings"
	"sync"
	"time"

	"suwayomi-go/internal/cbz"
	"suwayomi-go/internal/source"
)

type smokeSample struct{ Manga, Chapter, Search string }

var smokeIDs = map[string]string{"noyacg": "6492346234228542735", "jinmantiantang": "6286738698187452081", "picacomic": "5768337869316468367", "manhuagui": "7057750772596492765", "baozimanhuaplus": "4654438345013653772", "copymanga": "6696312508930833206", "bilimanga": "7289707411592168382", "hanime1": "2853734405579058222", "manwayuplus": "1506592945012434101", "vomicmh": "3001986353"}

func smoke(ctx context.Context, argv []string) error {
	flags := flag.NewFlagSet("smoke", flag.ContinueOnError)
	names := flags.String("sources", "noyacg,jinmantiantang,picacomic,manhuagui,baozimanhuaplus,copymanga,bilimanga,hanime1,manwayuplus,vomicmh", "comma-separated source names")
	prefs := flags.String("prefs", "", "mode-0600 source preferences JSON")
	samples := flags.String("samples", "", "JSON with manga, chapter and search per source")
	if err := flags.Parse(argv); err != nil {
		return errors.New("invalid smoke flags")
	}
	values := map[string]map[string]string{}
	if *prefs != "" {
		f, err := os.Open(*prefs)
		if err != nil {
			return errors.New("cannot open smoke preferences file")
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
			return errors.New("smoke preferences must be a mode-0600 regular file")
		}
		if json.NewDecoder(f).Decode(&values) != nil {
			return errors.New("invalid smoke preferences")
		}
	}
	fixtures := map[string]smokeSample{}
	if *samples != "" {
		b, err := os.ReadFile(*samples)
		if err != nil || json.Unmarshal(b, &fixtures) != nil {
			return errors.New("invalid smoke samples")
		}
	}
	registry := source.NewRegistry()
	source.Builtins(registry, "")
	if err := source.RegisterNative(registry, os.Getenv("SUWAYOMI_GO_HTTP_PROXY"), func(id string) map[string]string { return values[id] }); err != nil {
		return err
	}
	selected := strings.Split(*names, ",")
	for _, name := range selected {
		if _, ok := smokeIDs[name]; !ok {
			return errors.New("unknown smoke source")
		}
	}
	results := make([][]string, len(selected))
	var workers sync.WaitGroup
	for index, name := range selected {
		workers.Add(1)
		go func() {
			defer workers.Done()
			results[index] = smokeOne(ctx, registry.Get(smokeIDs[name]), fixtures[name], name == "jinmantiantang")
		}()
	}
	workers.Wait()
	failed := false
	fmt.Println("source\tpopular\tlatest\tsearch\tdetails\tchapters\tpages\timage")
	for index, row := range results {
		fmt.Println(selected[index] + "\t" + strings.Join(row, "\t"))
		for _, cell := range row {
			if !strings.HasPrefix(cell, "PASS") {
				failed = true
			}
		}
	}
	if failed {
		return errors.New("some source smoke operations failed")
	}
	return nil
}

func smokeOne(parent context.Context, s source.Source, f smokeSample, decodeJM bool) []string {
	var results []string
	run := func(test func(context.Context) (int, error)) {
		ctx, cancel := context.WithTimeout(parent, 18*time.Second)
		defer cancel()
		count, err := test(ctx)
		var status source.HTTPError
		var copyStatus source.CopyAPIError
		switch {
		case err == nil && count > 0:
			results = append(results, fmt.Sprintf("PASS(%d)", count))
		case err == nil:
			results = append(results, "FAIL(empty)")
		case errors.As(err, &status):
			results = append(results, fmt.Sprintf("FAIL(HTTP %d)", status))
		case errors.As(err, &copyStatus):
			results = append(results, fmt.Sprintf("FAIL(API %d)", copyStatus))
		default:
			results = append(results, "FAIL("+smokeError(err)+")")
		}
	}
	browse := func(ctx context.Context, out *source.MangaPage, err error) (int, error) {
		if err != nil {
			return 0, err
		}
		if out == nil || len(out.Mangas) == 0 {
			return 0, nil
		}
		if f.Manga == "" {
			f.Manga = out.Mangas[0].URL
		}
		if f.Search == "" {
			f.Search = out.Mangas[0].Title
		}
		return len(out.Mangas), nil
	}
	run(func(ctx context.Context) (int, error) { p, e := s.Popular(ctx, 1); return browse(ctx, p, e) })
	run(func(ctx context.Context) (int, error) { p, e := s.Latest(ctx, 1); return browse(ctx, p, e) })
	run(func(ctx context.Context) (int, error) { p, e := s.Search(ctx, 1, f.Search); return browse(ctx, p, e) })
	run(func(ctx context.Context) (int, error) {
		if f.Manga == "" {
			return 0, errors.New("manga sample unavailable")
		}
		m, e := s.MangaDetails(ctx, f.Manga)
		if e == nil && m != nil && m.Title != "" {
			return 1, nil
		}
		return 0, e
	})
	run(func(ctx context.Context) (int, error) {
		if f.Manga == "" {
			return 0, errors.New("manga sample unavailable")
		}
		c, e := s.ChapterList(ctx, f.Manga)
		if f.Chapter == "" && len(c) > 0 {
			f.Chapter = c[0].URL
		}
		return len(c), e
	})
	var pages []source.PageInfo
	run(func(ctx context.Context) (int, error) {
		if f.Chapter == "" {
			return 0, errors.New("chapter sample unavailable")
		}
		list, e := s.PageList(ctx, f.Chapter)
		pages = list
		return len(pages), e
	})
	run(func(ctx context.Context) (int, error) {
		if len(pages) == 0 {
			return 0, errors.New("page sample unavailable")
		}
		b, _, e := s.FetchImage(ctx, pages[0])
		if e != nil {
			return 0, e
		}
		if len(b) > cbz.Limit || cbz.ContentType(b) == "" {
			return 0, errors.New("invalid image")
		}
		if decodeJM {
			if _, _, e = image.Decode(bytes.NewReader(b)); e != nil {
				return 0, errors.New("JMComic output could not be decoded")
			}
		}
		return len(b), nil
	})
	return results
}

func smokeError(err error) string {
	// Report known messages only. Third-party errors may contain signed URLs.
	for _, known := range []string{"NoyAcg requires an account", "NoyAcg login rejected", "NoyAcg session rejected", "Pica requires an account", "Pica protocol signing settings are missing", "Pica login rejected", "JMComic protocol secret is missing", "upstream request failed", "unexpected upstream JSON", "Manhuagui reader script missing or unsupported", "page sample unavailable", "chapter sample unavailable", "manga sample unavailable", "invalid image", "JMComic output could not be decoded"} {
		if err.Error() == known {
			return known
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	return "upstream or parser failure"
}
