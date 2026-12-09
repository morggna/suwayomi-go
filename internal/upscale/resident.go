package upscale

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"suwayomi-go/internal/cbz"
)

var errWorkerExited = errors.New("resident worker exited")
var errWorkerRejected = errors.New("resident worker rejected image")
var errWorkerDraining = errors.New("resident worker is draining")

type workerProcess struct {
	cmd     *exec.Cmd
	path    string
	done    chan struct{}
	active  int
	tainted bool
}

type residentWorker struct {
	mu         sync.Mutex
	process    *workerProcess
	ttl        time.Duration
	timer      *time.Timer
	generation uint64
	closed     bool
	start      func(string) *exec.Cmd
}

func (w *residentWorker) available() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.process == nil {
		return false
	}
	select {
	case <-w.process.done:
		return false
	default:
		return true
	}
}

func (w *residentWorker) stopLocked() {
	p := w.process
	if p == nil {
		return
	}
	w.process = nil
	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-p.done:
	case <-timer.C:
		_ = p.cmd.Process.Kill()
		<-p.done
	}
}

func (w *residentWorker) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	if w.timer != nil {
		w.timer.Stop()
	}
	w.stopLocked()
}

func (w *residentWorker) acquire() (*workerProcess, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil, errWorkerExited
	}
	if w.process != nil {
		select {
		case <-w.process.done:
			w.process = nil
		default:
			if w.process.tainted {
				return nil, errWorkerDraining
			}
		}
	}
	if w.process == nil {
		dir, err := os.MkdirTemp("/tmp", "suwayomi-worker-")
		if err != nil {
			return nil, err
		}
		path := filepath.Join(dir, "worker.sock")
		cmd := w.start(path)
		if err = cmd.Start(); err != nil {
			_ = os.Remove(dir)
			return nil, err
		}
		p := &workerProcess{cmd: cmd, path: path, done: make(chan struct{})}
		w.process = p
		go func() {
			_ = cmd.Wait()
			_ = os.Remove(path)
			_ = os.Remove(dir)
			close(p.done)
		}()
	}
	if w.timer != nil {
		w.timer.Stop()
	}
	w.generation++
	w.process.active++
	return w.process, nil
}

func (w *residentWorker) release(p *workerProcess, interrupted bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	p.active--
	p.tainted = p.tainted || interrupted
	if w.process != p || p.active != 0 || w.closed {
		return
	}
	if p.tainted {
		w.stopLocked()
		return
	}
	generation := w.generation
	w.timer = time.AfterFunc(w.ttl, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.process == p && p.active == 0 && generation == w.generation {
			w.stopLocked()
		}
	})
}

func (w *residentWorker) render(ctx context.Context, image []byte, quality, scale, noise int) ([]byte, error) {
	if len(image) == 0 || len(image) > cbz.Limit {
		return nil, errOutputSize
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p, err := w.acquire()
		if err != nil {
			return nil, err
		}
		data, err := p.render(ctx, image, quality, scale, noise)
		w.release(p, errors.Is(err, context.DeadlineExceeded) && !errors.Is(context.Cause(ctx), errForegroundBudget))
		if !errors.Is(err, errWorkerExited) {
			return data, err
		}
	}
	return nil, errWorkerExited
}

func (p *workerProcess) render(ctx context.Context, image []byte, quality, scale, noise int) ([]byte, error) {
	var dial net.Dialer
	var conn net.Conn
	for {
		var err error
		conn, err = dial.DialContext(ctx, "unix", p.path)
		if err == nil {
			break
		}
		timer := time.NewTimer(20 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-p.done:
			timer.Stop()
			return nil, errWorkerExited
		case <-timer.C:
		}
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	var header [7]byte
	header[0], header[1], header[2] = byte(quality), byte(scale), byte(noise)
	binary.BigEndian.PutUint32(header[3:], uint32(len(image)))
	transfer := net.Buffers{header[:], image}
	if _, err := transfer.WriteTo(conn); err != nil {
		return nil, p.ioError(ctx, err)
	}
	var reply [5]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		return nil, p.ioError(ctx, err)
	}
	if reply[0] == 2 {
		return nil, errOutputSize
	}
	if reply[0] != 0 {
		return nil, errWorkerRejected
	}
	size := binary.BigEndian.Uint32(reply[1:])
	if size == 0 || size > cbz.Limit {
		return nil, errOutputSize
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(conn, data); err != nil {
		return nil, p.ioError(ctx, err)
	}
	return data, nil
}

func (p *workerProcess) ioError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var networkError net.Error
	if errors.As(err, &networkError) && networkError.Timeout() {
		return context.DeadlineExceeded
	}
	// A socket reset can arrive immediately before Wait reaps a crashed child.
	timer := time.NewTimer(100 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-p.done:
		return errWorkerExited
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return err
	}
}
