package nc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestParseArgs(t *testing.T) {
	var stderr bytes.Buffer
	cfg, err := ParseArgs("gonc", []string{"-l", "-v", "-c", "-s", "-x", "-N", "-w", "5", "127.0.0.1:9000"}, &stderr)
	if err != nil {
		t.Fatalf("ParseArgs returned unexpected error: %v", err)
	}
	if !cfg.Listen || !cfg.Verbose || !cfg.Checksum || !cfg.Stats || !cfg.Hexdump || !cfg.ShutdownOnEOF {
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
	cfg, err := ParseArgs("gonc", []string{"-lvN", "127.0.0.1:9000"}, &stderr)
	if err != nil {
		t.Fatalf("ParseArgs returned unexpected error: %v", err)
	}
	if !cfg.Listen || !cfg.Verbose || !cfg.ShutdownOnEOF {
		t.Fatalf("expected -lvN to set Listen, Verbose, ShutdownOnEOF, got %+v", cfg)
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

// TestBug1And2_HalfCloseAndStdoutPurity verifies T1 & T2:
// - Client with -N closes write side on stdin EOF, allowing server with open stdin to finish.
// - Stats and SHA-256 checksum go to stderr only, never polluting stdout.
func TestBug1And2_HalfCloseAndStdoutPurity(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	// Use a pipe for server stdin that stays open (simulating interactive terminal).
	srvStdinR, srvStdinW := io.Pipe()
	defer srvStdinW.Close()
	defer srvStdinR.Close()

	var srvStdout, srvStderr bytes.Buffer
	srvDone := make(chan int, 1)
	go func() {
		cfg := Config{
			Listen:   true,
			Addr:     addr,
			Stats:    true,
			Checksum: true,
		}
		srvDone <- Run(context.Background(), cfg, srvStdinR, &srvStdout, &srvStderr)
	}()

	// Retry dialing briefly until server is listening.
	var cliStdout, cliStderr bytes.Buffer
	payload := "abc\n12345"
	cliCode := 1
	for i := 0; i < 30; i++ {
		cliStdout.Reset()
		cliStderr.Reset()
		cfg := Config{
			Addr:          addr,
			Stats:         true,
			Checksum:      true,
			ShutdownOnEOF: true,
			Timeout:       time.Second,
		}
		cliCode = Run(context.Background(), cfg, strings.NewReader(payload), &cliStdout, &cliStderr)
		if cliCode == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if cliCode != 0 {
		t.Fatalf("client failed with exit code %d, stderr=%q", cliCode, cliStderr.String())
	}

	select {
	case srvCode := <-srvDone:
		if srvCode != 0 {
			t.Fatalf("server exit code = %d, stderr=%q", srvCode, srvStderr.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server hung even after client sent EOF with -N")
	}

	// Verify stdout contains ONLY the exact payload (no stats/checksum leaked).
	if got := srvStdout.String(); got != payload {
		t.Fatalf("server stdout = %q, want %q", got, payload)
	}
	if got := cliStdout.String(); got != "" {
		t.Fatalf("client stdout = %q, want empty", got)
	}

	// Verify stderr contains expected SHA-256 checksum and ends with newline.
	wantSum := sha256.Sum256([]byte(payload))
	wantHex := hex.EncodeToString(wantSum[:])
	if !strings.Contains(srvStderr.String(), wantHex) {
		t.Fatalf("server stderr missing checksum %s: %q", wantHex, srvStderr.String())
	}
	if !strings.HasSuffix(srvStderr.String(), "\n") {
		t.Fatalf("server stderr does not end with newline: %q", srvStderr.String())
	}
	if !strings.Contains(cliStderr.String(), wantHex) {
		t.Fatalf("client stderr missing checksum %s: %q", wantHex, cliStderr.String())
	}
}

// TestBug3_ReadWithDataAndError verifies io.Reader contract: n > 0 with err == io.EOF must not drop bytes.
type dataAndEOFReader struct {
	data []byte
	done bool
}

func (r *dataAndEOFReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	r.done = true
	n := copy(p, r.data)
	return n, io.EOF
}

func TestBug3_ReadWithDataAndError(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	received := make(chan string, 1)
	go func() {
		data, _ := io.ReadAll(c2)
		received <- string(data)
	}()

	var stdout, stderr bytes.Buffer
	cfg := Config{ShutdownOnEOF: true}
	go func() {
		// Wait briefly for client write, then close c2 to finish relay.
		time.Sleep(50 * time.Millisecond)
		_ = c2.Close()
	}()

	err := relayConn(context.Background(), cfg, c1, &dataAndEOFReader{data: []byte("final-chunk")}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("relayConn error: %v", err)
	}
	if got := <-received; got != "final-chunk" {
		t.Fatalf("received = %q, want %q", got, "final-chunk")
	}
}

// TestBug4_StatsZeroBytesNoNaN verifies T3: 0 bytes or 0 elapsed time must never produce NaN or Inf.
func TestBug4_StatsZeroBytesNoNaN(t *testing.T) {
	m := newMeter("to", "127.0.0.1:9000", true, nil)
	line := m.Snapshot().FormatSummary(true, true)
	if strings.Contains(line, "NaN") || strings.Contains(line, "Inf") {
		t.Fatalf("zero-byte stats contained NaN/Inf: %q", line)
	}
	if !strings.Contains(line, "0.0 B") {
		t.Fatalf("expected 0.0 B in summary, got %q", line)
	}

	// Single chunk written instantaneously has Elapsed == 0: must also not produce NaN/Inf.
	m.Record([]byte("abc"))
	line2 := m.Snapshot().FormatSummary(true, false)
	if strings.Contains(line2, "NaN") || strings.Contains(line2, "Inf") {
		t.Fatalf("zero-elapsed stats contained NaN/Inf: %q", line2)
	}
}

// TestBug5_HexdumpDirectionalAndFlushed verifies T5: direction prefixes '>'/'<' and clean flushing.
func TestBug5_HexdumpDirectionalAndFlushed(t *testing.T) {
	var buf bytes.Buffer
	d := newSharedHexDumper(&buf)
	tx := d.NewStream('>')
	rx := d.NewStream('<')

	tx.Write([]byte("hi"))
	rx.Write([]byte("ok"))
	d.Close()

	out := buf.String()
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 flushed hex lines, got %d: %q", len(lines), out)
	}
	if !strings.HasPrefix(lines[0], "> 00000000") || !strings.Contains(lines[0], "|hi|") {
		t.Fatalf("unexpected tx hex line: %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "< 00000000") || !strings.Contains(lines[1], "|ok|") {
		t.Fatalf("unexpected rx hex line: %q", lines[1])
	}
}

// TestBug6_ExitCodeBinary verifies failures return exit code 1 (never 2).
func TestBug6_ExitCodeBinary(t *testing.T) {
	var stdout, stderr bytes.Buffer
	cfg := Config{Addr: "127.0.0.1:1", Timeout: 200 * time.Millisecond}
	code := Run(context.Background(), cfg, strings.NewReader(""), &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
}

// TestBug7_ContextCancelFlushesSummary verifies signal/context cancellation prints hexdump, stats, checksum to stderr.
func TestBug7_ContextCancelFlushesSummary(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	serverGot := make(chan struct{})
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 5)
		_, _ = io.ReadFull(conn, buf)
		close(serverGot)
		// Keep connection open until client cancels.
		_, _ = io.Copy(io.Discard, conn)
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	stdinR, stdinW := io.Pipe()
	defer stdinW.Close()

	var stdout, stderr bytes.Buffer
	done := make(chan int, 1)
	go func() {
		cfg := Config{
			Addr:     ln.Addr().String(),
			Stats:    true,
			Checksum: true,
			Hexdump:  true,
			Timeout:  time.Second,
		}
		done <- Run(ctx, cfg, stdinR, &stdout, &stderr)
	}()

	_, _ = stdinW.Write([]byte("hello"))
	<-serverGot
	cancel()

	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit code on cancel = %d, want 0 (stderr=%q)", code, stderr.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not exit on context cancellation")
	}

	out := stderr.String()
	if !strings.Contains(out, "|hello|") {
		t.Fatalf("expected flushed hexdump on cancel, got stderr=%q", out)
	}
	if !strings.Contains(out, "sha256(to ") {
		t.Fatalf("expected checksum summary on cancel, got stderr=%q", out)
	}
}
