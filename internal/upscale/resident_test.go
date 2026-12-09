package upscale

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"
)

func TestWorkerFixture(t *testing.T) {
	path := os.Getenv("SUWAYOMI_WORKER_FIXTURE")
	if path == "" {
		return
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		os.Exit(5)
	}
	for {
		conn, err := listener.Accept()
		if err != nil {
			os.Exit(5)
		}
		var header [7]byte
		if _, err := io.ReadFull(conn, header[:]); err != nil {
			os.Exit(5)
		}
		data := make([]byte, binary.BigEndian.Uint32(header[3:]))
		if _, err := io.ReadFull(conn, data); err != nil {
			os.Exit(5)
		}
		if os.Getenv("SUWAYOMI_WORKER_CRASH") == "1" {
			os.Exit(7)
		}
		if bytes.Equal(data, []byte("stall")) {
			time.Sleep(time.Hour)
		}
		if bytes.Equal(data, []byte("cancel")) {
			if err := os.WriteFile(path+".received", nil, 0600); err != nil {
				os.Exit(5)
			}
			_, _ = conn.Read(header[:1])
			_ = conn.Close()
			continue
		}
		var reply [5]byte
		binary.BigEndian.PutUint32(reply[1:], uint32(len(data)))
		_, _ = conn.Write(reply[:])
		_, _ = conn.Write(data)
		_ = conn.Close()
	}
}

func TestResidentCancelKeepsWorker(t *testing.T) {
	var path string
	var starts atomic.Int32
	w := &residentWorker{ttl: time.Hour, start: func(socket string) *exec.Cmd {
		path = socket
		starts.Add(1)
		cmd := exec.Command(os.Args[0], "-test.run=^TestWorkerFixture$")
		cmd.Env = append(os.Environ(), "SUWAYOMI_WORKER_FIXTURE="+socket)
		return cmd
	}}
	t.Cleanup(w.close)
	deadline, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	if _, err := w.render(deadline, []byte("ready"), 92, 2, 1); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(deadline)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := w.render(ctx, []byte("cancel"), 92, 2, 1)
		result <- err
	}()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(path + ".received"); err == nil {
			break
		}
		select {
		case <-deadline.Done():
			t.Fatal("worker did not receive the request")
		case <-ticker.C:
		}
	}
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	output, err := w.render(deadline, []byte("next"), 92, 2, 1)
	if err != nil || string(output) != "next" || starts.Load() != 1 {
		t.Fatalf("worker was not reused after cancellation: %v", err)
	}
}

func TestResidentTimeoutDrainsAndRecycles(t *testing.T) {
	var starts atomic.Int32
	w := &residentWorker{ttl: time.Hour, start: func(path string) *exec.Cmd {
		starts.Add(1)
		cmd := exec.Command(os.Args[0], "-test.run=^TestWorkerFixture$")
		cmd.Env = append(os.Environ(), "SUWAYOMI_WORKER_FIXTURE="+path)
		return cmd
	}}
	t.Cleanup(w.close)
	healthy, err := w.acquire()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	_, err = w.render(ctx, []byte("stall"), 90, 2, 1)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) || !w.available() {
		t.Fatalf("expected timeout while healthy call drains, got %v", err)
	}
	if _, err := w.acquire(); !errors.Is(err, errWorkerDraining) {
		t.Fatalf("draining process accepted new work: %v", err)
	}
	w.release(healthy, false)
	select {
	case <-healthy.done:
	default:
		t.Fatal("tainted worker still running")
	}
	ctx, cancel = context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	output, err := w.render(ctx, []byte("next"), 90, 2, 1)
	if err != nil || string(output) != "next" || starts.Load() != 2 {
		t.Fatalf("replacement did not render: %v", err)
	}
}

func TestResidentReuseIdleAndCrashRecovery(t *testing.T) {
	for _, crash := range []bool{false, true} {
		var starts atomic.Int32
		w := &residentWorker{ttl: 100 * time.Millisecond, start: func(path string) *exec.Cmd {
			cmd := exec.Command(os.Args[0], "-test.run=^TestWorkerFixture$")
			cmd.Env = append(os.Environ(), "SUWAYOMI_WORKER_FIXTURE="+path)
			if starts.Add(1) == 1 && crash {
				cmd.Env = append(cmd.Env, "SUWAYOMI_WORKER_CRASH=1")
			}
			return cmd
		}}
		t.Cleanup(w.close)
		if w.available() || starts.Load() != 0 {
			t.Fatal("worker started eagerly")
		}
		for range 3 {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			output, err := w.render(ctx, []byte("fixture pixels"), 90, 2, 1)
			cancel()
			if err != nil || !bytes.Equal(output, []byte("fixture pixels")) {
				t.Fatal("worker request failed", err)
			}
		}
		want := int32(1)
		if crash {
			want++
		}
		if starts.Load() != want {
			t.Fatal("unexpected worker starts", starts.Load())
		}
		w.mu.Lock()
		process := w.process
		w.mu.Unlock()
		select {
		case <-process.done:
		case <-time.After(3 * time.Second):
			t.Fatal("idle worker did not exit")
		}
		if w.available() {
			t.Fatal("resident status stayed active")
		}
	}
}
