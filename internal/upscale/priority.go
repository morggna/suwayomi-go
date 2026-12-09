package upscale

import (
	"context"
	"errors"
	"sync"
)

var errForegroundQueueFull = errors.New("foreground render queue full")

// renderQueue grants one render at a time. Foreground requests are FIFO and
// cancel speculative work as soon as they arrive.
type renderTicket struct{ marker byte }

type renderQueue struct {
	mu         sync.Mutex
	changed    chan struct{}
	foreground []*renderTicket
	busy       bool
	preempt    context.CancelFunc
}

func (q *renderQueue) notify() {
	close(q.changed)
	q.changed = make(chan struct{})
}

func (q *renderQueue) acquire(ctx context.Context, background bool) (context.Context, func(), error) {
	q.mu.Lock()
	if q.changed == nil {
		q.changed = make(chan struct{})
	}
	var ticket renderTicket
	if !background {
		if len(q.foreground) >= 2 {
			q.mu.Unlock()
			return nil, nil, errForegroundQueueFull
		}
		q.foreground = append(q.foreground, &ticket)
		if q.preempt != nil {
			q.preempt()
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			if !background {
				for i, pending := range q.foreground {
					if pending == &ticket {
						q.foreground = append(q.foreground[:i], q.foreground[i+1:]...)
						break
					}
				}
				q.notify()
			}
			q.mu.Unlock()
			return nil, nil, err
		}
		if !q.busy && (len(q.foreground) == 0 || q.foreground[0] == &ticket) {
			var cancel context.CancelFunc
			q.busy = true
			if background {
				ctx, cancel = context.WithCancel(ctx)
				q.preempt = cancel
			} else {
				q.foreground = q.foreground[1:]
			}
			q.mu.Unlock()
			return ctx, func() {
				q.mu.Lock()
				if cancel != nil {
					cancel()
				}
				q.preempt = nil
				q.busy = false
				q.notify()
				q.mu.Unlock()
			}, nil
		}
		changed := q.changed
		q.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-changed:
		}
		q.mu.Lock()
	}
}
