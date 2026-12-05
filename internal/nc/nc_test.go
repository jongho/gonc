package nc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func reserveTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserveTCPPort: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func reserveUDPPort(t *testing.T) int {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserveUDPPort: %v", err)
	}
	port := pc.LocalAddr().(*net.UDPAddr).Port
	_ = pc.Close()
	return port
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

func TestHalfCloseAndStdoutPurity(t *testing.T) {
	port := reserveTCPPort(t)

	srvStdinR, srvStdinW := io.Pipe()
	defer srvStdinW.Close()
	defer srvStdinR.Close()

	var srvStdout, srvStderr bytes.Buffer
	srvDone := make(chan int, 1)
	go func() {
		cfg := Config{
			Listen:   true,
			Host:     "127.0.0.1",
			Ports:    []int{port},
			Stats:    true,
			Checksum: true,
		}
		srvDone <- Run(context.Background(), cfg, srvStdinR, &srvStdout, &srvStderr)
	}()

	var cliStdout, cliStderr bytes.Buffer
	payload := "abc\n12345"
	cliCode := 1
	for i := 0; i < 30; i++ {
		cliStdout.Reset()
		cliStderr.Reset()
		cfg := Config{
			Host:          "127.0.0.1",
			Ports:         []int{port},
			Stats:         true,
			Checksum:      true,
			ShutdownOnEOF: true,
			Verbose:       1,
			Timeout:       time.Second,
		}
		cliCode = Run(context.Background(), cfg, strings.NewReader(payload), &cliStdout, &cliStderr)
		if cliCode == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if cliCode != 0 {
		t.Fatalf("client failed: code=%d stderr=%q", cliCode, cliStderr.String())
	}

	select {
	case srvCode := <-srvDone:
		if srvCode != 0 {
			t.Fatalf("server exit code = %d, stderr=%q", srvCode, srvStderr.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server hung after client sent EOF with -N")
	}

	if got := srvStdout.String(); got != payload {
		t.Fatalf("server stdout = %q, want %q", got, payload)
	}
	if got := cliStdout.String(); got != "" {
		t.Fatalf("client stdout = %q, want empty", got)
	}

	wantSum := sha256.Sum256([]byte(payload))
	wantHex := hex.EncodeToString(wantSum[:])
	if !strings.Contains(srvStderr.String(), wantHex) {
		t.Fatalf("server stderr missing checksum %s: %q", wantHex, srvStderr.String())
	}
	if !strings.Contains(cliStderr.String(), "succeeded!") {
		t.Fatalf("client stderr missing nc-style verbose message: %q", cliStderr.String())
	}
}

type dataAndEOFReader struct {
	data []byte
	done bool
}

func (r *dataAndEOFReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	r.done = true
	return copy(p, r.data), io.EOF
}

func TestReadWithDataAndError(t *testing.T) {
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
		time.Sleep(50 * time.Millisecond)
		_ = c2.Close()
	}()

	pump := newStdinPump(context.Background(), cfg, &dataAndEOFReader{data: []byte("final-chunk")})
	if err := relayConn(context.Background(), cfg, c1, pump, &stdout, &stderr); err != nil {
		t.Fatalf("relayConn error: %v", err)
	}
	if got := <-received; got != "final-chunk" {
		t.Fatalf("received = %q, want %q", got, "final-chunk")
	}
}

func TestStatsZeroBytesNoNaN(t *testing.T) {
	m := newMeter("to", "127.0.0.1:9000", true, nil)
	line := m.Snapshot().FormatSummary(true, true)
	if strings.Contains(line, "NaN") || strings.Contains(line, "Inf") {
		t.Fatalf("zero-byte stats contained NaN/Inf: %q", line)
	}
	m.Record([]byte("abc"))
	line2 := m.Snapshot().FormatSummary(true, false)
	if strings.Contains(line2, "NaN") || strings.Contains(line2, "Inf") {
		t.Fatalf("zero-elapsed stats contained NaN/Inf: %q", line2)
	}
}

func TestHexdumpDirectionalAndFlushed(t *testing.T) {
	var buf bytes.Buffer
	d := newSharedHexDumper(&buf)
	tx := d.NewStream('>')
	rx := d.NewStream('<')

	tx.Write([]byte("hi"))
	rx.Write([]byte("ok"))
	d.Close()

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 lines, got %d: %q", len(lines), buf.String())
	}
	if !strings.HasPrefix(lines[0], "> 00000000") || !strings.Contains(lines[0], "|hi|") {
		t.Fatalf("unexpected tx line: %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "< 00000000") || !strings.Contains(lines[1], "|ok|") {
		t.Fatalf("unexpected rx line: %q", lines[1])
	}
}

func TestKeepOpenMultipleConnections(t *testing.T) {
	port := reserveTCPPort(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var srvStdout, srvStderr bytes.Buffer
	srvDone := make(chan int, 1)
	go func() {
		cfg := Config{
			Listen:      true,
			KeepOpen:    true,
			DetachStdin: true,
			Host:        "127.0.0.1",
			Ports:       []int{port},
		}
		srvDone <- Run(ctx, cfg, nil, &srvStdout, &srvStderr)
	}()

	sendOnce := func(msg string) {
		t.Helper()
		var out, errBuf bytes.Buffer
		for i := 0; i < 30; i++ {
			out.Reset()
			errBuf.Reset()
			cfg := Config{
				Host:          "127.0.0.1",
				Ports:         []int{port},
				ShutdownOnEOF: true,
				Timeout:       time.Second,
			}
			if Run(context.Background(), cfg, strings.NewReader(msg), &out, &errBuf) == 0 {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("failed sending %q: %s", msg, errBuf.String())
	}

	sendOnce("first-")
	sendOnce("second")

	cancel()
	select {
	case code := <-srvDone:
		if code != 0 {
			t.Fatalf("server exit code = %d, stderr=%q", code, srvStderr.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("keep-open server did not stop on cancel")
	}

	if got := srvStdout.String(); got != "first-second" {
		t.Fatalf("server stdout = %q, want %q", got, "first-second")
	}
}

func TestQuitAfterEOF(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	received := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		b, _ := io.ReadAll(conn)
		received <- string(b)
	}()

	var stdout, stderr bytes.Buffer
	start := time.Now()
	cfg := Config{
		Host:         "127.0.0.1",
		Ports:        []int{port},
		QuitAfterEOF: true,
		QuitDelay:    0,
		Timeout:      2 * time.Second,
	}
	code := Run(context.Background(), cfg, strings.NewReader("quick"), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("Run exit code = %d, stderr=%q", code, stderr.String())
	}
	if time.Since(start) > time.Second {
		t.Fatal("-q 0 took too long to exit")
	}
	if got := <-received; got != "quick" {
		t.Fatalf("server got %q, want %q", got, "quick")
	}
}

func TestIdleTimeoutClosesConnection(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.Copy(io.Discard, conn)
	}()

	stdinR, stdinW := io.Pipe()
	defer stdinW.Close()

	var stdout, stderr bytes.Buffer
	start := time.Now()
	cfg := Config{
		Host:    "127.0.0.1",
		Ports:   []int{port},
		Timeout: 150 * time.Millisecond,
	}
	code := Run(context.Background(), cfg, stdinR, &stdout, &stderr)
	elapsed := time.Since(start)
	if code != 0 {
		t.Fatalf("idle timeout exit code = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	if elapsed < 120*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("idle timeout elapsed = %v, unexpected", elapsed)
	}
}

func TestDetachStdinDoesNotRead(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		_, _ = conn.Write([]byte("from-server"))
		_ = conn.Close()
	}()

	panicReader := io.Reader(panicOnRead{})
	var stdout, stderr bytes.Buffer
	cfg := Config{
		Host:        "127.0.0.1",
		Ports:       []int{port},
		DetachStdin: true,
		Timeout:     time.Second,
	}
	code := Run(context.Background(), cfg, panicReader, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, stderr=%q", code, stderr.String())
	}
	if stdout.String() != "from-server" {
		t.Fatalf("stdout = %q, want %q", stdout.String(), "from-server")
	}
}

type panicOnRead struct{}

func (panicOnRead) Read([]byte) (int, error) {
	panic("stdin should not be read when -d is set")
}

func TestCRLFEndToEnd(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	gotCh := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		b, _ := io.ReadAll(conn)
		gotCh <- string(b)
	}()

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Host:          "127.0.0.1",
		Ports:         []int{port},
		CRLF:          true,
		ShutdownOnEOF: true,
		Timeout:       time.Second,
	}
	if code := Run(context.Background(), cfg, strings.NewReader("GET / HTTP/1.0\n\n"), &stdout, &stderr); code != 0 {
		t.Fatalf("code=%d stderr=%q", code, stderr.String())
	}
	if got := <-gotCh; got != "GET / HTTP/1.0\r\n\r\n" {
		t.Fatalf("got %q, want CRLF", got)
	}
}

func TestUDPRoundTrip(t *testing.T) {
	port := reserveUDPPort(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var srvStdout, srvStderr bytes.Buffer
	srvDone := make(chan int, 1)
	go func() {
		cfg := Config{
			Listen:   true,
			UDP:      true,
			IPv4Only: true,
			Host:     "127.0.0.1",
			Ports:    []int{port},
			Timeout:  500 * time.Millisecond,
		}
		srvDone <- Run(ctx, cfg, strings.NewReader("pong"), &srvStdout, &srvStderr)
	}()

	time.Sleep(50 * time.Millisecond)

	var cliStdout, cliStderr bytes.Buffer
	cliCfg := Config{
		UDP:      true,
		IPv4Only: true,
		Host:     "127.0.0.1",
		Ports:    []int{port},
		Timeout:  300 * time.Millisecond,
	}
	code := Run(context.Background(), cliCfg, strings.NewReader("ping"), &cliStdout, &cliStderr)
	if code != 0 {
		t.Fatalf("udp client code = %d, stderr=%q", code, cliStderr.String())
	}

	cancel()
	<-srvDone

	if srvStdout.String() != "ping" {
		t.Fatalf("udp server stdout = %q, want %q", srvStdout.String(), "ping")
	}
	if cliStdout.String() != "pong" {
		t.Fatalf("udp client stdout = %q, want %q", cliStdout.String(), "pong")
	}
}

func TestUnixSocketRoundTrip(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skipping unix domain socket test on windows")
	}

	t.Run("gonc client to unix echo server", func(t *testing.T) {
		sockPath := filepath.Join(t.TempDir(), "echo.sock")
		ln, err := net.Listen("unix", sockPath)
		if err != nil {
			t.Fatalf("listen unix: %v", err)
		}
		defer ln.Close()

		go func() {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			data, _ := io.ReadAll(conn)
			_, _ = conn.Write([]byte("echo:" + string(data)))
		}()

		var cliStdout, cliStderr bytes.Buffer
		cfg := Config{
			Unix:          true,
			UnixPath:      sockPath,
			ShutdownOnEOF: true,
			Timeout:       time.Second,
		}
		if code := Run(context.Background(), cfg, strings.NewReader("unix-hello"), &cliStdout, &cliStderr); code != 0 {
			t.Fatalf("unix client failed: code=%d stderr=%q", code, cliStderr.String())
		}
		if cliStdout.String() != "echo:unix-hello" {
			t.Fatalf("unix client stdout = %q, want %q", cliStdout.String(), "echo:unix-hello")
		}
	})

	t.Run("gonc unix listen server", func(t *testing.T) {
		sockPath := filepath.Join(t.TempDir(), "srv.sock")
		var srvStdout, srvStderr bytes.Buffer
		srvDone := make(chan int, 1)
		go func() {
			cfg := Config{
				Listen:      true,
				Unix:        true,
				UnixPath:    sockPath,
				DetachStdin: true,
			}
			srvDone <- Run(context.Background(), cfg, nil, &srvStdout, &srvStderr)
		}()

		var conn net.Conn
		var err error
		for i := 0; i < 30; i++ {
			conn, err = net.Dial("unix", sockPath)
			if err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if err != nil {
			t.Fatalf("dial unix server: %v", err)
		}
		_, _ = conn.Write([]byte("to-unix-server"))
		_ = conn.Close()

		select {
		case srvCode := <-srvDone:
			if srvCode != 0 {
				t.Fatalf("unix server code=%d stderr=%q", srvCode, srvStderr.String())
			}
		case <-time.After(2 * time.Second):
			t.Fatal("unix server hung")
		}

		if srvStdout.String() != "to-unix-server" {
			t.Fatalf("unix server stdout = %q, want %q", srvStdout.String(), "to-unix-server")
		}
	})
}

func TestPortScanTCPAndUDP(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	openPort := ln.Addr().(*net.TCPAddr).Port
	closedPort := reserveTCPPort(t)

	// Open port scan returns 0 with nc-like verbose output.
	var out, errBuf bytes.Buffer
	cfg := Config{
		ZeroIO:   true,
		IPv4Only: true,
		Verbose:  1,
		Host:     "127.0.0.1",
		Ports:    []int{closedPort, openPort},
		Timeout:  500 * time.Millisecond,
	}
	if code := Run(context.Background(), cfg, nil, &out, &errBuf); code != 0 {
		t.Fatalf("scan with open port returned %d, want 0 (stderr=%q)", code, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), strconv.Itoa(openPort)+" port [tcp/*] succeeded!") {
		t.Fatalf("unexpected scan stderr: %q", errBuf.String())
	}

	// Closed port only returns 1.
	errBuf.Reset()
	cfg.Ports = []int{closedPort}
	if code := Run(context.Background(), cfg, nil, &out, &errBuf); code != 1 {
		t.Fatalf("scan with closed port returned %d, want 1", code)
	}

	// UDP scan against listening UDP socket reports estimated open.
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("udp listen: %v", err)
	}
	defer pc.Close()
	udpPort := pc.LocalAddr().(*net.UDPAddr).Port

	errBuf.Reset()
	udpCfg := Config{
		ZeroIO:   true,
		UDP:      true,
		IPv4Only: true,
		Verbose:  1,
		Host:     "127.0.0.1",
		Ports:    []int{udpPort},
		Timeout:  100 * time.Millisecond,
	}
	if code := Run(context.Background(), udpCfg, nil, &out, &errBuf); code != 0 {
		t.Fatalf("udp scan returned %d, want 0 (stderr=%q)", code, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "estimated open") {
		t.Fatalf("expected 'estimated open' in udp scan stderr, got %q", errBuf.String())
	}
}

func TestSourceAddrAndPortBinding(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	targetPort := ln.Addr().(*net.TCPAddr).Port
	srcPort := reserveTCPPort(t)

	remoteAddrCh := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		remoteAddrCh <- conn.RemoteAddr().String()
		_ = conn.Close()
	}()

	var out, errBuf bytes.Buffer
	cfg := Config{
		IPv4Only:   true,
		Host:       "127.0.0.1",
		Ports:      []int{targetPort},
		SourceAddr: "127.0.0.1",
		SourcePort: strconv.Itoa(srcPort),
		Timeout:    time.Second,
	}
	if code := Run(context.Background(), cfg, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("code=%d stderr=%q", code, errBuf.String())
	}
	wantRemote := net.JoinHostPort("127.0.0.1", strconv.Itoa(srcPort))
	if got := <-remoteAddrCh; got != wantRemote {
		t.Fatalf("server saw remote %q, want %q", got, wantRemote)
	}
}

func TestContextCancelFlushesSummary(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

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
			Host:     "127.0.0.1",
			Ports:    []int{port},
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
