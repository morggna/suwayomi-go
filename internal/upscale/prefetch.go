package upscale

import (
	"context"
	"sync"
	"time"
)

const (
	prefetchLimit = 256
	prefetchDelay = 200 * time.Millisecond
)

type prefetchKey struct{ chapter, page int }
type prefetchJob struct {
	key  prefetchKey
	load func(context.Context, int, int) ([]byte, error)
}
type prefetchQueue struct {
	mu          sync.Mutex
	jobs        []prefetchJob
	queued      map[prefetchKey]bool
	completed   map[int]bool
	chapter     int
	focus       context.Context
	cancelFocus context.CancelFunc
	wake        chan struct{}
	ctx         context.Context
	cancel      context.CancelFunc
	done        chan struct{}
}

// StartPrefetch creates one speculative loader. The render queue yields its
// GPU work to foreground requests. Concurrency one disables prefetch.
func (e *Engine) StartPrefetch(ctx context.Context) {
	if e.settings.Concurrency < 2 || e.prefetch != nil {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	q := &prefetchQueue{ctx: ctx, cancel: cancel, done: make(chan struct{}), wake: make(chan struct{}, 1)}
	e.prefetch = q
	go e.workPrefetch(q)
}

func (e *Engine) Close() {
	if e.prefetch != nil {
		e.prefetch.cancel()
		<-e.prefetch.done
	}
	e.resident.close()
}

// FocusPrefetch replaces speculative work when the reader changes chapters.
func (e *Engine) FocusPrefetch(chapter int) {
	if !e.Enabled() || e.prefetch == nil {
		return
	}
	q := e.prefetch
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.focus != nil && q.chapter == chapter {
		return
	}
	if q.cancelFocus != nil {
		q.cancelFocus()
	}
	q.focus, q.cancelFocus = context.WithCancel(q.ctx)
	q.chapter = chapter
	q.jobs = nil
	q.queued = make(map[prefetchKey]bool)
	q.completed = make(map[int]bool)
}

// Prefetch offers a half-open page range for the current chapter.
func (e *Engine) Prefetch(chapter, start, end int, load func(context.Context, int, int) ([]byte, error)) {
	if !e.Enabled() || e.prefetch == nil || start >= end {
		return
	}
	q := e.prefetch
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.focus == nil || q.focus.Err() != nil || q.chapter != chapter {
		return
	}
	for page := max(0, start); page < end && len(q.jobs) < prefetchLimit; page++ {
		key := prefetchKey{chapter, page}
		if q.queued[key] || q.completed[page] {
			continue
		}
		q.queued[key] = true
		q.jobs = append(q.jobs, prefetchJob{key, load})
	}
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (e *Engine) workPrefetch(q *prefetchQueue) {
	defer close(q.done)
	for q.ctx.Err() == nil {
		q.mu.Lock()
		if len(q.jobs) == 0 {
			q.mu.Unlock()
			select {
			case <-q.ctx.Done():
				return
			case <-q.wake:
				continue
			}
		}
		job := q.jobs[0]
		focus := q.focus
		q.jobs[0] = prefetchJob{}
		q.jobs = q.jobs[1:]
		q.mu.Unlock()
		var status string
		if e.Enabled() && focus.Err() == nil {
			ctx, cancel := context.WithTimeout(focus, time.Duration(e.settings.Timeout)*time.Second)
			data, err := job.load(ctx, job.key.chapter, job.key.page)
			cancel()
			if err == nil {
				// Give the reader time to request its next visible page after paint.
				timer := time.NewTimer(prefetchDelay)
				select {
				case <-timer.C:
					_, status = e.page(focus, "", job.key.chapter, job.key.page, data, true)
				case <-focus.Done():
					timer.Stop()
				}
			}
		}
		q.mu.Lock()
		if q.focus == focus {
			if status == "preempted" && len(q.jobs) < prefetchLimit {
				q.jobs = append(q.jobs, job)
			} else {
				delete(q.queued, job.key)
				if status == "1" {
					if len(q.completed) >= prefetchLimit {
						clear(q.completed)
					}
					q.completed[job.key.page] = true
				}
			}
		}
		q.mu.Unlock()
	}
}
