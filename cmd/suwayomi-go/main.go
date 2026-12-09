package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"suwayomi-go/internal/auth"
	"suwayomi-go/internal/config"
	"suwayomi-go/internal/db"
	"suwayomi-go/internal/download"
	"suwayomi-go/internal/graphql"
	"suwayomi-go/internal/media"
	"suwayomi-go/internal/migrate"
	"suwayomi-go/internal/source"
	"suwayomi-go/internal/upscale"
	"suwayomi-go/internal/webui"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if e := run(ctx, os.Args[1:]); e != nil {
		log.Print(e)
		os.Exit(1)
	}
}
func run(ctx context.Context, args []string) error {
	if len(args) > 0 && args[0] == "smoke" {
		return smoke(ctx, args[1:])
	}
	mode := "serve"
	if len(args) > 0 {
		mode = args[0]
		args = args[1:]
	}
	var from, user string
	switch mode {
	case "migrate":
		flags := flag.NewFlagSet(mode, flag.ContinueOnError)
		flags.SetOutput(os.Stderr)
		flags.StringVar(&from, "from-url", "", "source Suwayomi URL")
		flags.StringVar(&user, "username", "", "source username")
		for _, arg := range args {
			if arg == "--password" || arg == "-password" || len(arg) >= 11 && arg[:11] == "--password=" || len(arg) >= 10 && arg[:10] == "-password=" {
				return errors.New("supply the source password through MIGRATE_PASSWORD")
			}
		}
		if e := flags.Parse(args); e != nil {
			return errors.New("invalid migration flags")
		}
		if from == "" || flags.NArg() != 0 {
			return errors.New("migrate requires --from-url")
		}
	case "serve":
		if len(args) != 0 {
			return errors.New("serve takes no arguments")
		}
	default:
		return errors.New("usage: suwayomi-go [serve|migrate --from-url URL --username USER]")
	}
	c, e := config.Load()
	if e != nil {
		return e
	}
	databasePath := os.Getenv("SUWAYOMI_GO_DATABASE_PATH")
	if databasePath == "" {
		databasePath = filepath.Join(c.DataDir, "suwayomi.sqlite")
	}
	d, e := db.Open(databasePath)
	if e != nil {
		return e
	}
	defer d.Close()
	if mode == "migrate" {
		client, e := migrate.New(from)
		if e != nil {
			return e
		}
		client.CacheDir = c.CacheDir
		result, e := client.Run(ctx, d, c.DownloadsDir, user, os.Getenv("MIGRATE_PASSWORD"))
		if e != nil {
			return e
		}
		fmt.Printf("Imported %d categories, %d titles, %d chapters. Matched %d CBZs.\n", result.Categories, result.Mangas, result.Chapters, result.Matched)
		fmt.Printf("Cached %d covers. Skipped %d unavailable covers.\n", client.CoversImported, client.CoversSkipped)
		return nil
	}
	return serve(ctx, c, d)
}
func serve(ctx context.Context, c config.Config, d *db.DB) error {
	if e := os.MkdirAll(c.DownloadsDir, 0755); e != nil {
		return e
	}
	prefs, e := config.OpenPreferences(c.DataDir)
	if e != nil {
		return e
	}
	processor := upscale.New(c.Settings, c.CacheDir)
	processor.StartPrefetch(ctx)
	defer processor.Close()
	processor.SetDisplaySettings(webui.LoadSettings(c.Settings, prefs.Get("server")))
	httpClient, e := source.NewHTTPClient(c.HTTPProxy)
	if e != nil {
		return e
	}
	a := auth.Auth{Mode: c.AuthMode, Username: c.AuthUsername, PasswordHash: c.AuthPasswordHash, Secret: []byte(c.JWTSecret)}
	registry := source.NewRegistry()
	source.Builtins(registry, c.DownloadsDir)
	if e := source.RegisterNative(registry, c.HTTPProxy, prefs.Get); e != nil {
		return e
	}
	dl := &download.Manager{DB: d, Sources: registry, Dir: c.DownloadsDir}
	defer dl.Stop()
	mediaServer := media.Server{DB: d, Auth: a, Sources: registry, Downloads: dl, Client: httpClient, Cache: c.CacheDir, Upscale: processor}
	gql, e := (&graphql.Server{DB: d, Auth: a, Sources: registry, Downloads: dl, PrefetchChapter: mediaServer.PrefetchShortChapter}).Handler()
	if e != nil {
		return e
	}
	mux := http.NewServeMux()
	mux.Handle("/api/graphql", gql)
	mediaServer.Register(mux)
	(&webui.Server{Auth: a, Preferences: prefs, Sources: registry, DB: d, Upscale: processor, Started: time.Now()}).Register(mux)
	server := &http.Server{Addr: net.JoinHostPort(c.BindAddr, strconv.Itoa(c.Port)), Handler: protectBrowserWrites(webui.Compress(media.WithoutRedirects(mux)), c.AuthMode == "NONE", os.Getenv("SUWAYOMI_GO_PUBLIC_ORIGIN")), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 90 * time.Second, IdleTimeout: 60 * time.Second}
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = server.Shutdown(shutdown)
		case <-done:
		}
	}()
	log.Printf("Suwayomi Go listening on %s", server.Addr)
	if e = server.ListenAndServe(); errors.Is(e, http.ErrServerClosed) {
		return nil
	}
	return e
}
