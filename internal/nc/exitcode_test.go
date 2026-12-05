package nc

import (
	"bytes"
	"context"
	"net"
	"strings"
	"testing"
	"time"
)

// OpenBSD nc exits 0 when at least one of several ports connected.
func TestClientExitCodeWithSomePortsClosed(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	open := ln.Addr().(*net.TCPAddr).Port
	closed := reserveTCPPort(t)

	run := func(ports ...int) (int, string) {
		var stdout, stderr bytes.Buffer
		cfg := Config{Host: "127.0.0.1", Ports: ports, ShutdownOnEOF: true, Timeout: time.Second}
		return Run(context.Background(), cfg, strings.NewReader(""), &stdout, &stderr), stderr.String()
	}

	if code, errOut := run(open, closed); code != 0 {
		t.Fatalf("open+closed exit code = %d, want 0 (stderr=%q)", code, errOut)
	}
	if code, errOut := run(closed, open); code != 0 {
		t.Fatalf("closed+open exit code = %d, want 0 (stderr=%q)", code, errOut)
	}
	if code, _ := run(closed); code != 1 {
		t.Fatalf("closed only exit code = %d, want 1", code)
	}
}
