package nc

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// lockedBuffer is a bytes.Buffer safe for concurrent Write and String.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// startDetachedClient connects to the listener without reading stdin and collects
// what the server sends. Canceling the returned func closes the connection.
func startDetachedClient(t *testing.T, port int) (*lockedBuffer, func()) {
	t.Helper()
	out := &lockedBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		cfg := Config{Host: "127.0.0.1", Ports: []int{port}, DetachStdin: true}
		for i := 0; i < 50 && ctx.Err() == nil; i++ {
			var errBuf bytes.Buffer
			if Run(ctx, cfg, nil, out, &errBuf) == 0 {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	return out, func() {
		cancel()
		<-done
	}
}

// Regression test for -l -k losing stdin data: input written after one connection
// ends must reach the next connection instead of being consumed by a stale reader.
func TestKeepOpenSharesStdinAcrossConnections(t *testing.T) {
	port := reserveTCPPort(t)
	stdinR, stdinW := io.Pipe()
	defer stdinW.Close()

	srvCtx, srvCancel := context.WithCancel(context.Background())
	defer srvCancel()
	var srvOut, srvErr lockedBuffer
	srvDone := make(chan int, 1)
	go func() {
		cfg := Config{Listen: true, KeepOpen: true, Host: "127.0.0.1", Ports: []int{port}}
		srvDone <- Run(srvCtx, cfg, stdinR, &srvOut, &srvErr)
	}()

	out1, stop1 := startDetachedClient(t, port)
	time.Sleep(100 * time.Millisecond) // let the server accept the first connection
	if _, err := io.WriteString(stdinW, "line1\n"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "line1 on first connection", func() bool { return out1.String() == "line1\n" })
	stop1()
	time.Sleep(100 * time.Millisecond) // first session ends on the server

	// Written while no client is connected: must be kept for the next connection.
	if _, err := io.WriteString(stdinW, "line2\n"); err != nil {
		t.Fatal(err)
	}

	out2, stop2 := startDetachedClient(t, port)
	defer stop2()
	waitFor(t, "line2 on second connection", func() bool { return strings.Contains(out2.String(), "line2\n") })
	if _, err := io.WriteString(stdinW, "line3\n"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "line3 on second connection", func() bool { return out2.String() == "line2\nline3\n" })

	if got := out1.String(); got != "line1\n" {
		t.Fatalf("first connection got %q, want %q", got, "line1\n")
	}

	srvCancel()
	select {
	case <-srvDone:
	case <-time.After(2 * time.Second):
		t.Fatal("server did not stop")
	}
}

func TestStdinPumpUnreadKeepsTail(t *testing.T) {
	ctx := context.Background()
	p := newStdinPump(ctx, Config{}, strings.NewReader("abcdef"))
	chunk, ok, err := p.next(ctx)
	if !ok || err != nil || string(chunk) != "abcdef" {
		t.Fatalf("next = %q, %v, %v", chunk, ok, err)
	}
	p.unread(chunk[3:])
	chunk, ok, _ = p.next(ctx)
	if !ok || string(chunk) != "def" {
		t.Fatalf("after unread next = %q, %v", chunk, ok)
	}
	if _, ok, err := p.next(ctx); ok || err != nil {
		t.Fatalf("expected EOF, got ok=%v err=%v", ok, err)
	}
}
