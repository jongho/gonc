package nc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func startEchoTCPServer(t *testing.T, banner string) (string, int) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				if banner != "" {
					_, _ = io.WriteString(conn, banner)
				}
				data, _ := io.ReadAll(conn)
				_, _ = conn.Write([]byte("echo:" + string(data)))
			}(c)
		}
	}()

	addr := ln.Addr().(*net.TCPAddr)
	return addr.IP.String(), addr.Port
}

func bridgeConns(a, b net.Conn) {
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(b, a)
		if cw, ok := b.(closeWriter); ok {
			_ = cw.CloseWrite()
		}
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(a, b)
		if cw, ok := a.(closeWriter); ok {
			_ = cw.CloseWrite()
		}
		done <- struct{}{}
	}()
	<-done
	<-done
}

func TestProxyHTTPConnect(t *testing.T) {
	targetHost, targetPort := startEchoTCPServer(t, "BANNER:")

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen proxy: %v", err)
	}
	defer ln.Close()

	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("alice:secret"))
	gotAuthCh := make(chan string, 1)

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		br := bufio.NewReader(conn)
		req, err := http.ReadRequest(br)
		if err != nil || req.Method != http.MethodConnect {
			_, _ = io.WriteString(conn, "HTTP/1.1 400 Bad Request\r\n\r\n")
			return
		}
		gotAuthCh <- req.Header.Get("Proxy-Authorization")

		up, err := net.Dial("tcp4", req.Host)
		if err != nil {
			_, _ = io.WriteString(conn, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
			return
		}
		defer up.Close()

		_, _ = io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
		bridgeConns(conn, up)
	}()

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Host:          targetHost,
		Ports:         []int{targetPort},
		ProxyAddr:     ln.Addr().String(),
		ProxyProto:    "connect",
		ProxyUser:     "alice",
		ProxyPass:     "secret",
		ShutdownOnEOF: true,
		Timeout:       2 * time.Second,
	}
	if code := Run(context.Background(), cfg, strings.NewReader("hello-http"), &stdout, &stderr); code != 0 {
		t.Fatalf("code=%d stderr=%q", code, stderr.String())
	}
	if got := <-gotAuthCh; got != wantAuth {
		t.Fatalf("Proxy-Authorization = %q, want %q", got, wantAuth)
	}
	if stdout.String() != "BANNER:echo:hello-http" {
		t.Fatalf("stdout = %q, want %q", stdout.String(), "BANNER:echo:hello-http")
	}

	// Verify non-2xx HTTP CONNECT status (e.g. 407) fails cleanly with status text.
	errLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen err proxy: %v", err)
	}
	defer errLn.Close()
	go func() {
		c, err := errLn.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = http.ReadRequest(bufio.NewReader(c))
		_, _ = io.WriteString(c, "HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic\r\n\r\n")
	}()

	stdout.Reset()
	stderr.Reset()
	cfg.ProxyAddr = errLn.Addr().String()
	if code := Run(context.Background(), cfg, strings.NewReader("x"), &stdout, &stderr); code != 1 {
		t.Fatalf("407 expected code=1, got %d", code)
	}
	if !strings.Contains(stderr.String(), "407 Proxy Authentication Required") {
		t.Fatalf("expected 407 status in stderr, got %q", stderr.String())
	}
}

func TestProxySOCKS4And4A(t *testing.T) {
	targetHost, targetPort := startEchoTCPServer(t, "")

	runMockSOCKS4 := func(t *testing.T, expectDomain string) (string, <-chan string) {
		t.Helper()
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen socks4: %v", err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		userCh := make(chan string, 1)

		go func() {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer conn.Close()

			br := bufio.NewReader(conn)
			var hdr [8]byte
			if _, err := io.ReadFull(br, hdr[:]); err != nil {
				return
			}
			if hdr[0] != 0x04 || hdr[1] != 0x01 {
				return
			}
			port := int(binary.BigEndian.Uint16(hdr[2:4]))
			userBytes, err := br.ReadBytes(0x00)
			if err != nil {
				return
			}
			userCh <- string(userBytes[:len(userBytes)-1])

			var dialHost string
			if hdr[4] == 0 && hdr[5] == 0 && hdr[6] == 0 && hdr[7] != 0 {
				domBytes, err := br.ReadBytes(0x00)
				if err != nil {
					return
				}
				dom := string(domBytes[:len(domBytes)-1])
				if dom != expectDomain {
					_, _ = conn.Write([]byte{0x00, 0x5b, 0, 0, 0, 0, 0, 0})
					return
				}
				dialHost = targetHost
			} else {
				dialHost = net.IP(hdr[4:8]).String()
			}

			up, err := net.Dial("tcp4", net.JoinHostPort(dialHost, strconv.Itoa(port)))
			if err != nil {
				_, _ = conn.Write([]byte{0x00, 0x5b, 0, 0, 0, 0, 0, 0})
				return
			}
			defer up.Close()

			_, _ = conn.Write([]byte{0x00, 0x5a, 0, 0, 0, 0, 0, 0})
			bridgeConns(conn, up)
		}()

		return ln.Addr().String(), userCh
	}

	t.Run("SOCKS4 IPv4", func(t *testing.T) {
		proxyAddr, userCh := runMockSOCKS4(t, "")
		var stdout, stderr bytes.Buffer
		cfg := Config{
			Host:          targetHost,
			Ports:         []int{targetPort},
			ProxyAddr:     proxyAddr,
			ProxyProto:    "4",
			ProxyUser:     "bob",
			ShutdownOnEOF: true,
			Timeout:       2 * time.Second,
		}
		if code := Run(context.Background(), cfg, strings.NewReader("via-s4"), &stdout, &stderr); code != 0 {
			t.Fatalf("code=%d stderr=%q", code, stderr.String())
		}
		if gotUser := <-userCh; gotUser != "bob" {
			t.Fatalf("socks4 user = %q, want bob", gotUser)
		}
		if stdout.String() != "echo:via-s4" {
			t.Fatalf("stdout = %q, want echo:via-s4", stdout.String())
		}
	})

	t.Run("SOCKS4A domain", func(t *testing.T) {
		proxyAddr, userCh := runMockSOCKS4(t, "internal.example")
		var stdout, stderr bytes.Buffer
		cfg := Config{
			Host:          "internal.example",
			Ports:         []int{targetPort},
			ProxyAddr:     proxyAddr,
			ProxyProto:    "4A",
			ProxyUser:     "carol",
			ShutdownOnEOF: true,
			Timeout:       2 * time.Second,
		}
		if code := Run(context.Background(), cfg, strings.NewReader("via-s4a"), &stdout, &stderr); code != 0 {
			t.Fatalf("code=%d stderr=%q", code, stderr.String())
		}
		if gotUser := <-userCh; gotUser != "carol" {
			t.Fatalf("socks4a user = %q, want carol", gotUser)
		}
		if stdout.String() != "echo:via-s4a" {
			t.Fatalf("stdout = %q, want echo:via-s4a", stdout.String())
		}
	})
}

func TestProxySOCKS5NoAuthAndUserPass(t *testing.T) {
	targetHost, targetPort := startEchoTCPServer(t, "")

	startMockSOCKS5 := func(t *testing.T, requireUser, requirePass string) string {
		t.Helper()
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen socks5: %v", err)
		}
		t.Cleanup(func() { _ = ln.Close() })

		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				go func(c net.Conn) {
					defer c.Close()

					var greetHdr [2]byte
					if _, err := io.ReadFull(c, greetHdr[:]); err != nil || greetHdr[0] != 0x05 {
						return
					}
					methods := make([]byte, greetHdr[1])
					if _, err := io.ReadFull(c, methods); err != nil {
						return
					}

					if requireUser != "" {
						if !slices.Contains(methods, 0x02) {
							_, _ = c.Write([]byte{0x05, 0xff})
							return
						}
						_, _ = c.Write([]byte{0x05, 0x02})

						var ahdr [2]byte
						if _, err := io.ReadFull(c, ahdr[:]); err != nil {
							return
						}
						ubuf := make([]byte, ahdr[1])
						if _, err := io.ReadFull(c, ubuf); err != nil {
							return
						}
						var plen [1]byte
						if _, err := io.ReadFull(c, plen[:]); err != nil {
							return
						}
						pbuf := make([]byte, plen[0])
						if _, err := io.ReadFull(c, pbuf); err != nil {
							return
						}
						if string(ubuf) != requireUser || string(pbuf) != requirePass {
							_, _ = c.Write([]byte{0x01, 0x01})
							return
						}
						_, _ = c.Write([]byte{0x01, 0x00})
					} else {
						_, _ = c.Write([]byte{0x05, 0x00})
					}

					var reqHdr [4]byte
					if _, err := io.ReadFull(c, reqHdr[:]); err != nil || reqHdr[0] != 0x05 || reqHdr[1] != 0x01 {
						return
					}

					var host string
					switch reqHdr[3] {
					case 0x01:
						var ip [4]byte
						_, _ = io.ReadFull(c, ip[:])
						host = net.IP(ip[:]).String()
					case 0x03:
						var dlen [1]byte
						_, _ = io.ReadFull(c, dlen[:])
						dom := make([]byte, dlen[0])
						_, _ = io.ReadFull(c, dom)
						host = targetHost // map domain to local test echo server
					case 0x04:
						var ip [16]byte
						_, _ = io.ReadFull(c, ip[:])
						host = net.IP(ip[:]).String()
					default:
						return
					}
					var pbuf [2]byte
					_, _ = io.ReadFull(c, pbuf[:])
					port := int(binary.BigEndian.Uint16(pbuf[:]))

					up, err := net.Dial("tcp4", net.JoinHostPort(host, strconv.Itoa(port)))
					if err != nil {
						_, _ = c.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
						return
					}
					defer up.Close()

					_, _ = c.Write([]byte{0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1, 0, 0})
					bridgeConns(c, up)
				}(conn)
			}
		}()

		return ln.Addr().String()
	}

	t.Run("SOCKS5 no-auth", func(t *testing.T) {
		proxyAddr := startMockSOCKS5(t, "", "")
		var stdout, stderr bytes.Buffer
		cfg := Config{
			Host:          "service.local",
			Ports:         []int{targetPort},
			ProxyAddr:     proxyAddr,
			ProxyProto:    "5",
			ShutdownOnEOF: true,
			Timeout:       2 * time.Second,
		}
		if code := Run(context.Background(), cfg, strings.NewReader("via-s5"), &stdout, &stderr); code != 0 {
			t.Fatalf("code=%d stderr=%q", code, stderr.String())
		}
		if stdout.String() != "echo:via-s5" {
			t.Fatalf("stdout = %q, want echo:via-s5", stdout.String())
		}
	})

	t.Run("SOCKS5 username/password auth success and failure", func(t *testing.T) {
		proxyAddr := startMockSOCKS5(t, "u1", "p1")
		var stdout, stderr bytes.Buffer
		cfg := Config{
			Host:          targetHost,
			Ports:         []int{targetPort},
			ProxyAddr:     proxyAddr,
			ProxyProto:    "5",
			ProxyUser:     "u1",
			ProxyPass:     "p1",
			ShutdownOnEOF: true,
			Timeout:       2 * time.Second,
		}
		if code := Run(context.Background(), cfg, strings.NewReader("authed"), &stdout, &stderr); code != 0 {
			t.Fatalf("auth success expected code=0, got %d stderr=%q", code, stderr.String())
		}
		if stdout.String() != "echo:authed" {
			t.Fatalf("stdout = %q, want echo:authed", stdout.String())
		}

		// Wrong password must fail cleanly with exit code 1.
		stdout.Reset()
		stderr.Reset()
		cfg.ProxyPass = "wrong"
		if code := Run(context.Background(), cfg, strings.NewReader("bad"), &stdout, &stderr); code != 1 {
			t.Fatalf("wrong password expected code=1, got %d", code)
		}
	})
}

func TestSocketOptionsEndToEnd(t *testing.T) {
	port := reserveTCPPort(t)
	var srvOut, srvErr bytes.Buffer
	srvDone := make(chan int, 1)
	go func() {
		cfg := Config{
			Listen:      true,
			IPv4Only:    true,
			DetachStdin: true,
			Host:        "127.0.0.1",
			Ports:       []int{port},
			RecvBuf:     65536,
			SendBuf:     65536,
			HasTOS:      true,
			TOS:         0x10, // lowdelay
			TTL:         32,
		}
		srvDone <- Run(context.Background(), cfg, nil, &srvOut, &srvErr)
	}()

	var cliOut, cliErr bytes.Buffer
	cliCode := 1
	for i := 0; i < 30; i++ {
		cliOut.Reset()
		cliErr.Reset()
		cfg := Config{
			IPv4Only:      true,
			Host:          "127.0.0.1",
			Ports:         []int{port},
			RecvBuf:       65536,
			SendBuf:       65536,
			HasTOS:        true,
			TOS:           0x10,
			TTL:           32,
			ShutdownOnEOF: true,
			Timeout:       time.Second,
		}
		cliCode = Run(context.Background(), cfg, strings.NewReader("sockopts-ok"), &cliOut, &cliErr)
		if cliCode == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if cliCode != 0 {
		t.Fatalf("client failed: code=%d stderr=%q", cliCode, cliErr.String())
	}

	select {
	case srvCode := <-srvDone:
		if srvCode != 0 {
			t.Fatalf("server code=%d stderr=%q", srvCode, srvErr.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server hung")
	}

	if srvOut.String() != "sockopts-ok" {
		t.Fatalf("server stdout = %q, want %q", srvOut.String(), "sockopts-ok")
	}
}

func TestRandomizePortsOrder(t *testing.T) {
	orig := make([]int, 20)
	for i := range orig {
		orig[i] = 8000 + i
	}
	origCopy := append([]int(nil), orig...)

	// Non-randomized returns identical order.
	same := orderedPorts(orig, false)
	if !slices.Equal(same, orig) {
		t.Fatalf("orderedPorts(false) changed order: %v", same)
	}

	// Randomized preserves exact set of ports, does not mutate orig, and shuffles order.
	sawDifferent := false
	for attempt := 0; attempt < 5; attempt++ {
		got := orderedPorts(orig, true)
		if !slices.Equal(orig, origCopy) {
			t.Fatal("orderedPorts mutated input slice")
		}
		if !slices.Equal(got, orig) {
			sawDifferent = true
		}
		sorted := append([]int(nil), got...)
		slices.Sort(sorted)
		if !slices.Equal(sorted, orig) {
			t.Fatalf("shuffled ports lost/corrupted elements: %v", got)
		}
	}
	if !sawDifferent {
		t.Fatal("orderedPorts(true) never produced a different permutation")
	}
}

func TestUDPRecvLimitServerAndClient(t *testing.T) {
	t.Run("UDP listen server -W 3 stops after 3 packets", func(t *testing.T) {
		port := reserveUDPPort(t)
		var srvOut, srvErr bytes.Buffer
		srvDone := make(chan int, 1)
		go func() {
			cfg := Config{
				Listen:      true,
				UDP:         true,
				IPv4Only:    true,
				DetachStdin: true,
				Host:        "127.0.0.1",
				Ports:       []int{port},
				RecvLimit:   3,
				Timeout:     2 * time.Second,
			}
			srvDone <- Run(context.Background(), cfg, nil, &srvOut, &srvErr)
		}()

		time.Sleep(50 * time.Millisecond)

		c, err := net.Dial("udp4", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			t.Fatalf("dial udp: %v", err)
		}
		defer c.Close()

		for i := 1; i <= 5; i++ {
			_, _ = fmt.Fprintf(c, "p%d,", i)
			time.Sleep(15 * time.Millisecond)
		}

		select {
		case code := <-srvDone:
			if code != 0 {
				t.Fatalf("server code=%d stderr=%q", code, srvErr.String())
			}
		case <-time.After(2 * time.Second):
			t.Fatal("UDP server with -W 3 did not terminate")
		}

		if srvOut.String() != "p1,p2,p3," {
			t.Fatalf("server stdout = %q, want %q", srvOut.String(), "p1,p2,p3,")
		}
	})

	t.Run("UDP client -W 2 stops after 2 reply packets", func(t *testing.T) {
		pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen udp: %v", err)
		}
		defer pc.Close()
		port := pc.LocalAddr().(*net.UDPAddr).Port

		go func() {
			buf := make([]byte, 64)
			n, from, err := pc.ReadFrom(buf)
			if err != nil || n == 0 {
				return
			}
			for i := 1; i <= 4; i++ {
				_, _ = pc.WriteTo([]byte(fmt.Sprintf("r%d,", i)), from)
				time.Sleep(15 * time.Millisecond)
			}
		}()

		var cliOut, cliErr bytes.Buffer
		start := time.Now()
		cfg := Config{
			UDP:       true,
			IPv4Only:  true,
			Host:      "127.0.0.1",
			Ports:     []int{port},
			RecvLimit: 2,
			Timeout:   3 * time.Second,
		}
		if code := Run(context.Background(), cfg, strings.NewReader("go"), &cliOut, &cliErr); code != 0 {
			t.Fatalf("client code=%d stderr=%q", code, cliErr.String())
		}
		if time.Since(start) > time.Second {
			t.Fatal("UDP client with -W 2 waited for timeout instead of exiting after 2 packets")
		}
		if cliOut.String() != "r1,r2," {
			t.Fatalf("client stdout = %q, want %q", cliOut.String(), "r1,r2,")
		}
	})
}
