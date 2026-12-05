package nc

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestParseArgs(t *testing.T) {
	var stderr bytes.Buffer
	cfg, err := ParseArgs("gonc", []string{"-l", "-v", "-c", "-s", "-x", "-w", "5", "127.0.0.1:9000"}, &stderr)
	if err != nil {
		t.Fatalf("ParseArgs returned unexpected error: %v", err)
	}
	if !cfg.Listen || !cfg.Verbose || !cfg.Checksum || !cfg.Stats || !cfg.Hexdump {
		t.Fatalf("expected all bool flags true, got %+v", cfg)
	}
	if cfg.Timeout != 5*time.Second {
		t.Fatalf("Timeout = %v, want 5s", cfg.Timeout)
	}
	if cfg.Addr != "127.0.0.1:9000" {
		t.Fatalf("Addr = %q, want 127.0.0.1:9000", cfg.Addr)
	}
}

func TestParseArgsBundledFlags(t *testing.T) {
	var stderr bytes.Buffer
	cfg, err := ParseArgs("gonc", []string{"-lv", "127.0.0.1:9000"}, &stderr)
	if err != nil {
		t.Fatalf("ParseArgs returned unexpected error: %v", err)
	}
	if !cfg.Listen || !cfg.Verbose {
		t.Fatalf("expected -lv to set Listen and Verbose, got %+v", cfg)
	}
}

func TestParseArgsMissingAddress(t *testing.T) {
	var stderr bytes.Buffer
	if _, err := ParseArgs("gonc", []string{"-l"}, &stderr); err == nil {
		t.Fatal("expected error for missing address")
	}
}

func TestParseArgsHelp(t *testing.T) {
	var stderr bytes.Buffer
	_, err := ParseArgs("gonc", []string{"-h"}, &stderr)
	if !errors.Is(err, ErrHelp) {
		t.Fatalf("err = %v, want ErrHelp", err)
	}
	if !strings.Contains(stderr.String(), "Usage: gonc") {
		t.Fatalf("expected usage text in stderr, got %q", stderr.String())
	}
}

func TestHuman(t *testing.T) {
	cases := []struct {
		in   uint64
		val  float64
		unit string
	}{
		{0, 0, "B"},
		{512, 512, "B"},
		{1024, 1, "KB"},
		{1024 * 1024, 1, "MB"},
		{1024 * 1024 * 1024, 1, "GB"},
	}
	for _, tc := range cases {
		gotVal, gotUnit := human(tc.in)
		if gotVal != tc.val || gotUnit != tc.unit {
			t.Errorf("human(%d) = (%v, %q), want (%v, %q)", tc.in, gotVal, gotUnit, tc.val, tc.unit)
		}
	}
}

func TestBaselineTCPTransfer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	serverGot := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 16)
		n, _ := io.ReadFull(conn, buf[:5])
		_, _ = conn.Write([]byte("world"))
		serverGot <- string(buf[:n])
	}()

	var stdout, stderr bytes.Buffer
	cfg := Config{Addr: ln.Addr().String(), Timeout: 2 * time.Second}
	code := Run(context.Background(), cfg, strings.NewReader("hello"), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("Run exit code = %d, stderr = %q", code, stderr.String())
	}
	if got := <-serverGot; got != "hello" {
		t.Fatalf("server got %q, want %q", got, "hello")
	}
	if got := stdout.String(); got != "world" {
		t.Fatalf("client stdout = %q, want %q", got, "world")
	}
}
