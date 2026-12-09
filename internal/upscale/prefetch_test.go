package upscale

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestForegroundBurstDefersAndCaches(t *testing.T) {
	settings := Defaults()
	settings.ForegroundTimeout = 1
	e := New(settings, t.TempDir())
	input := pngFixture(t, 1, 1)
	output, err := base64.StdEncoding.DecodeString("UklGRhwAAABXRUJQVlA4TA8AAAAvAUAAAAcQ/Y/+ByKi/wEA")
	if err != nil {
		t.Fatal(err)
	}
	var finished atomic.Int32
	allReturned := make(chan struct{})
	e.run = func(ctx context.Context, _ []byte, _ string) ([]byte, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-allReturned:
			return output, nil
		}
	}
	e.StartPrefetch(context.Background())
	defer e.Close()
	e.FocusPrefetch(1)
	var requests sync.WaitGroup
	for page := range 6 {
		requests.Add(1)
		go func() {
			defer requests.Done()
			start := time.Now()
			got, status := e.Page(context.Background(), "", 1, page, input, func() {
				finished.Add(1)
				e.Prefetch(1, page, page+1, func(context.Context, int, int) ([]byte, error) { return input, nil })
			})
			if elapsed := time.Since(start); elapsed > 1250*time.Millisecond || status != "skipped" || !bytes.Equal(got, input) {
				t.Errorf("page %d: expected bounded original fallback, got %s in %s", page, status, elapsed)
			}
		}()
	}
	requests.Wait()
	close(allReturned)
	if finished.Load() != 6 {
		t.Fatalf("expected six deferred pages, got %d", finished.Load())
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		e.prefetch.mu.Lock()
		completed := len(e.prefetch.completed)
		e.prefetch.mu.Unlock()
		if completed == 6 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("background prefetch did not cache all six deferred pages")
}

func TestPrefetchDeduplicatesAndStops(t *testing.T) {
	e := New(Defaults(), t.TempDir())
	e.StartPrefetch(context.Background())
	defer e.Close()
	started := make(chan struct{})
	load := func(ctx context.Context, _, _ int) ([]byte, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	e.FocusPrefetch(1)
	e.Prefetch(1, 38, 39, load)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("background worker did not start")
	}
	e.Prefetch(1, 38, 200, load)
	e.Prefetch(1, 0, 38, load)
	e.Prefetch(1, 0, 200, load)
	q := e.prefetch
	q.mu.Lock()
	if len(q.jobs) != 199 || len(q.queued) != 200 || q.jobs[0].key.page != 39 || q.jobs[161].key.page != 0 {
		q.mu.Unlock()
		t.Fatal("queue did not retain one full chapter starting from the resume page")
	}
	q.mu.Unlock()
	e.FocusPrefetch(2)
	newStarted := make(chan struct{})
	e.Prefetch(1, 0, 200, load)
	e.Prefetch(2, 0, 400, func(ctx context.Context, _, _ int) ([]byte, error) {
		close(newStarted)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	select {
	case <-newStarted:
	case <-time.After(time.Second):
		t.Fatal("chapter switch did not cancel the stale load")
	}
	q.mu.Lock()
	if len(q.jobs) != prefetchLimit-1 || len(q.queued) != prefetchLimit || q.jobs[0].key.chapter != 2 {
		q.mu.Unlock()
		t.Fatal("stale jobs remained or the new queue exceeded its bound")
	}
	q.mu.Unlock()
	stopped := make(chan struct{})
	go func() { e.Close(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("shutdown did not cancel page loading")
	}
}

func TestForegroundPreemptsPrefetch(t *testing.T) {
	e := New(Defaults(), t.TempDir())
	background := pngFixture(t, 2, 2)
	foreground := pngFixture(t, 1, 1)
	output, err := base64.StdEncoding.DecodeString("UklGRhwAAABXRUJQVlA4TA8AAAAvAUAAAAcQ/Y/+ByKi/wEA")
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	var first sync.Once
	e.run = func(ctx context.Context, data []byte, _ string) ([]byte, error) {
		if len(data) == len(background) {
			first.Do(func() { close(started) })
			<-ctx.Done()
			return nil, errors.New("background canceled")
		}
		return output, nil
	}
	e.StartPrefetch(context.Background())
	defer e.Close()
	e.FocusPrefetch(1)
	e.Prefetch(1, 0, 1, func(context.Context, int, int) ([]byte, error) { return background, nil })
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("background render did not start")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, status := e.Page(ctx, "", 2, 0, foreground); status != "1" {
		t.Fatal("foreground render waited on background work", status)
	}
}
