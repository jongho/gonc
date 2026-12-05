package nc

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestUDPProbeWaitHonorsTimeout(t *testing.T) {
	if got := udpProbeWait(0); got != defaultUDPProbeWait {
		t.Fatalf("udpProbeWait(0) = %v, want %v", got, defaultUDPProbeWait)
	}
	if got := udpProbeWait(3 * time.Second); got != 3*time.Second {
		t.Fatalf("udpProbeWait(3s) = %v, want 3s", got)
	}
}

// Like OpenBSD nc, a refused port is only reported with -v.
func TestClientConnectFailureMessageNeedsVerbose(t *testing.T) {
	port := reserveTCPPort(t)

	var stdout, stderr bytes.Buffer
	cfg := Config{Host: "127.0.0.1", Ports: []int{port}, DetachStdin: true}
	if code := Run(context.Background(), cfg, nil, &stdout, &stderr); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr without -v = %q, want empty", stderr.String())
	}

	stderr.Reset()
	cfg.Verbose = 1
	if code := Run(context.Background(), cfg, nil, &stdout, &stderr); code != 1 {
		t.Fatalf("exit code with -v = %d, want 1", code)
	}
	want := fmt.Sprintf("connect to 127.0.0.1 port %d (tcp) failed", port)
	if !strings.Contains(stderr.String(), want) {
		t.Fatalf("stderr with -v = %q, want it to contain %q", stderr.String(), want)
	}
}

// A unixgram client must bind its own path so the server can reply (-U -u).
func TestUnixgramClientReceivesReply(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unixgram is not supported on Windows")
	}
	sock := filepath.Join(t.TempDir(), "s.sock")

	srvCtx, srvCancel := context.WithCancel(context.Background())
	defer srvCancel()
	var srvOut, srvErr lockedBuffer
	srvDone := make(chan int, 1)
	go func() {
		cfg := Config{Listen: true, Unix: true, UDP: true, UnixPath: sock}
		srvDone <- Run(srvCtx, cfg, strings.NewReader("reply"), &srvOut, &srvErr)
	}()
	waitFor(t, "server socket", func() bool {
		_, err := os.Stat(sock)
		return err == nil
	})

	var cliOut, cliErr bytes.Buffer
	cfg := Config{Unix: true, UDP: true, UnixPath: sock, RecvLimit: 1, Timeout: 3 * time.Second}
	if code := Run(context.Background(), cfg, strings.NewReader("hello"), &cliOut, &cliErr); code != 0 {
		t.Fatalf("client exit code = %d, stderr=%q, server stderr=%q", code, cliErr.String(), srvErr.String())
	}
	if cliOut.String() != "reply" {
		t.Fatalf("client got %q, want %q (server stderr=%q)", cliOut.String(), "reply", srvErr.String())
	}
	if srvOut.String() != "hello" {
		t.Fatalf("server got %q, want %q", srvOut.String(), "hello")
	}

	leftovers, _ := filepath.Glob(filepath.Join(os.TempDir(), fmt.Sprintf("gonc-%d-*.sock", os.Getpid())))
	if len(leftovers) != 0 {
		t.Fatalf("temporary client sockets not removed: %v", leftovers)
	}

	srvCancel()
	<-srvDone
}

func TestIntervalReaderSplitsLongLine(t *testing.T) {
	in := bytes.Repeat([]byte("x"), maxIntervalLine+100)
	r := newIntervalReader(context.Background(), bytes.NewReader(in), time.Millisecond)
	buf := make([]byte, 2*maxIntervalLine)
	n, err := r.Read(buf)
	if err != nil {
		t.Fatalf("first read error: %v", err)
	}
	if n != maxIntervalLine {
		t.Fatalf("first read = %d bytes, want %d", n, maxIntervalLine)
	}
	rest, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("ReadAll error: %v", err)
	}
	if n+len(rest) != len(in) {
		t.Fatalf("total = %d, want %d", n+len(rest), len(in))
	}
}
