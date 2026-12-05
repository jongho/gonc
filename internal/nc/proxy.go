package nc

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// bufferedConn drains any bytes already buffered in a bufio.Reader before reading from the underlying net.Conn.
type bufferedConn struct {
	net.Conn
	br *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	if c.br.Buffered() > 0 {
		return c.br.Read(p)
	}
	return c.Conn.Read(p)
}

// CloseWrite forwards TCP half-close if supported by the underlying connection.
func (c *bufferedConn) CloseWrite() error {
	if cw, ok := c.Conn.(closeWriter); ok {
		return cw.CloseWrite()
	}
	return nil
}

func dialViaProxy(ctx context.Context, cfg Config, targetHost string, targetPort int) (net.Conn, error) {
	dialer, err := buildDialer(cfg)
	if err != nil {
		return nil, err
	}

	network := cfg.networkName()
	conn, err := dialer.DialContext(ctx, network, cfg.ProxyAddr)
	if err != nil {
		return nil, fmt.Errorf("connect to proxy %s: %w", cfg.ProxyAddr, err)
	}

	// Enforce timeout / context cancellation during proxy handshake.
	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-stopWatch:
		}
	}()
	if cfg.Timeout > 0 {
		_ = conn.SetDeadline(time.Now().Add(cfg.Timeout))
	}

	var resultConn net.Conn
	switch cfg.ProxyProto {
	case "connect":
		resultConn, err = handshakeHTTPConnect(conn, targetHost, targetPort, cfg.ProxyUser, cfg.ProxyPass)
	case "4":
		err = handshakeSOCKS4(ctx, conn, targetHost, targetPort, cfg.ProxyUser, false, cfg.NumericOnly)
		resultConn = conn
	case "4A":
		err = handshakeSOCKS4(ctx, conn, targetHost, targetPort, cfg.ProxyUser, true, cfg.NumericOnly)
		resultConn = conn
	case "5":
		err = handshakeSOCKS5(conn, targetHost, targetPort, cfg.ProxyUser, cfg.ProxyPass)
		resultConn = conn
	default:
		err = fmt.Errorf("unsupported proxy protocol %q", cfg.ProxyProto)
	}

	close(stopWatch)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}

	if cfg.Timeout > 0 {
		_ = resultConn.SetDeadline(time.Time{})
	}
	return resultConn, nil
}

func handshakeHTTPConnect(conn net.Conn, targetHost string, targetPort int, proxyUser, proxyPass string) (net.Conn, error) {
	authority := net.JoinHostPort(targetHost, strconv.Itoa(targetPort))

	var req strings.Builder
	fmt.Fprintf(&req, "CONNECT %s HTTP/1.1\r\n", authority)
	fmt.Fprintf(&req, "Host: %s\r\n", authority)
	if proxyUser != "" {
		cred := proxyUser + ":" + proxyPass
		encoded := base64.StdEncoding.EncodeToString([]byte(cred))
		fmt.Fprintf(&req, "Proxy-Authorization: Basic %s\r\n", encoded)
	}
	req.WriteString("\r\n")

	if _, err := io.WriteString(conn, req.String()); err != nil {
		return nil, fmt.Errorf("HTTP CONNECT write: %w", err)
	}

	br := bufio.NewReader(conn)
	statusCode, statusText, err := readHTTPConnectResponse(br)
	if err != nil {
		return nil, fmt.Errorf("HTTP CONNECT read response: %w", err)
	}
	if statusCode < 200 || statusCode >= 300 {
		return nil, fmt.Errorf("HTTP CONNECT failed: %s", statusText)
	}

	if br.Buffered() > 0 {
		return &bufferedConn{Conn: conn, br: br}, nil
	}
	return conn, nil
}

const maxHTTPConnectHeaderLines = 128

func readHTTPConnectResponse(br *bufio.Reader) (int, string, error) {
	statusLine, err := readHTTPLine(br)
	if err != nil {
		return 0, "", err
	}

	proto, rest, ok := strings.Cut(statusLine, " ")
	if !ok || !strings.HasPrefix(proto, "HTTP/") {
		return 0, "", fmt.Errorf("malformed status line %q", statusLine)
	}
	rest = strings.TrimLeft(rest, " ")
	codeStr, _, _ := strings.Cut(rest, " ")
	if len(codeStr) != 3 {
		return 0, "", fmt.Errorf("invalid status code in %q", statusLine)
	}
	code, err := strconv.Atoi(codeStr)
	if err != nil || code < 100 || code > 599 {
		return 0, "", fmt.Errorf("invalid status code %q", codeStr)
	}

	for i := 0; i < maxHTTPConnectHeaderLines; i++ {
		line, err := readHTTPLine(br)
		if err != nil {
			return 0, "", err
		}
		if line == "" {
			return code, rest, nil
		}
	}
	return 0, "", errors.New("too many response header lines")
}

func readHTTPLine(br *bufio.Reader) (string, error) {
	raw, err := br.ReadSlice('\n')
	if err != nil {
		if errors.Is(err, bufio.ErrBufferFull) {
			return "", errors.New("response header line too long")
		}
		return "", err
	}
	line := strings.TrimSuffix(string(raw), "\n")
	line = strings.TrimSuffix(line, "\r")
	return line, nil
}

func handshakeSOCKS4(ctx context.Context, conn net.Conn, targetHost string, targetPort int, user string, allow4A, numericOnly bool) error {
	var ip4 [4]byte
	useDomain := false

	if addr, err := netip.ParseAddr(targetHost); err == nil {
		if !addr.Is4() {
			return fmt.Errorf("SOCKS4/4A requires IPv4 address or hostname, got %q", targetHost)
		}
		ip4 = addr.As4()
	} else if allow4A {
		// SOCKS4A uses 0.0.0.1 sentinel IP and appends domain name after NUL-terminated userid.
		ip4 = [4]byte{0, 0, 0, 1}
		useDomain = true
	} else {
		if numericOnly {
			return fmt.Errorf("SOCKS4 with -n requires numeric IPv4 address, got %q", targetHost)
		}
		ips, err := net.DefaultResolver.LookupIP(ctx, "ip4", targetHost)
		if err != nil || len(ips) == 0 {
			return fmt.Errorf("SOCKS4 failed to resolve IPv4 for %q: %w", targetHost, err)
		}
		v4 := ips[0].To4()
		if v4 == nil {
			return fmt.Errorf("SOCKS4 resolved non-IPv4 address for %q", targetHost)
		}
		copy(ip4[:], v4)
	}

	// Build request: VN(4) CD(1) DSTPORT(2) DSTIP(4) USERID NUL [DOMAIN NUL]
	req := make([]byte, 0, 9+len(user)+len(targetHost)+1)
	req = append(req, 0x04, 0x01)
	req = binary.BigEndian.AppendUint16(req, uint16(targetPort))
	req = append(req, ip4[:]...)
	req = append(req, user...)
	req = append(req, 0x00)
	if useDomain {
		req = append(req, targetHost...)
		req = append(req, 0x00)
	}

	if _, err := conn.Write(req); err != nil {
		return fmt.Errorf("SOCKS4 write request: %w", err)
	}

	var resp [8]byte
	if _, err := io.ReadFull(conn, resp[:]); err != nil {
		return fmt.Errorf("SOCKS4 read reply: %w", err)
	}
	if resp[1] != 0x5a {
		return fmt.Errorf("SOCKS4 request rejected (code 0x%02x)", resp[1])
	}
	return nil
}

func handshakeSOCKS5(conn net.Conn, targetHost string, targetPort int, proxyUser, proxyPass string) error {
	// 1. Authentication method negotiation.
	var greeting []byte
	if proxyUser != "" {
		greeting = []byte{0x05, 0x02, 0x00, 0x02}
	} else {
		greeting = []byte{0x05, 0x01, 0x00}
	}
	if _, err := conn.Write(greeting); err != nil {
		return fmt.Errorf("SOCKS5 greeting write: %w", err)
	}

	var methodResp [2]byte
	if _, err := io.ReadFull(conn, methodResp[:]); err != nil {
		return fmt.Errorf("SOCKS5 greeting read: %w", err)
	}
	if methodResp[0] != 0x05 {
		return fmt.Errorf("SOCKS5 invalid version %d", methodResp[0])
	}

	switch methodResp[1] {
	case 0x00:
		// No authentication required.
	case 0x02:
		if proxyUser == "" {
			return errors.New("SOCKS5 proxy requires authentication (-P)")
		}
		user, pass := proxyUser, proxyPass
		if len(user) > 255 || len(pass) > 255 {
			return errors.New("SOCKS5 username/password exceeds 255 bytes")
		}
		authReq := make([]byte, 0, 3+len(user)+len(pass))
		authReq = append(authReq, 0x01, byte(len(user)))
		authReq = append(authReq, user...)
		authReq = append(authReq, byte(len(pass)))
		authReq = append(authReq, pass...)
		if _, err := conn.Write(authReq); err != nil {
			return fmt.Errorf("SOCKS5 auth write: %w", err)
		}
		var authResp [2]byte
		if _, err := io.ReadFull(conn, authResp[:]); err != nil {
			return fmt.Errorf("SOCKS5 auth read: %w", err)
		}
		if authResp[1] != 0x00 {
			return errors.New("SOCKS5 authentication failed")
		}
	case 0xff:
		return errors.New("SOCKS5 proxy rejected authentication methods")
	default:
		return fmt.Errorf("SOCKS5 unsupported auth method 0x%02x", methodResp[1])
	}

	// 2. CONNECT request.
	req := make([]byte, 0, 7+len(targetHost))
	req = append(req, 0x05, 0x01, 0x00)
	if addr, err := netip.ParseAddr(targetHost); err == nil {
		if addr.Is4() {
			ip4 := addr.As4()
			req = append(req, 0x01)
			req = append(req, ip4[:]...)
		} else {
			ip6 := addr.As16()
			req = append(req, 0x04)
			req = append(req, ip6[:]...)
		}
	} else {
		if len(targetHost) > 255 {
			return errors.New("SOCKS5 hostname exceeds 255 bytes")
		}
		req = append(req, 0x03, byte(len(targetHost)))
		req = append(req, targetHost...)
	}
	req = binary.BigEndian.AppendUint16(req, uint16(targetPort))

	if _, err := conn.Write(req); err != nil {
		return fmt.Errorf("SOCKS5 connect write: %w", err)
	}

	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return fmt.Errorf("SOCKS5 connect read header: %w", err)
	}
	if hdr[0] != 0x05 {
		return fmt.Errorf("SOCKS5 invalid reply version %d", hdr[0])
	}
	if hdr[1] != 0x00 {
		return fmt.Errorf("SOCKS5 connect failed: %s (code 0x%02x)", socks5ReplyText(hdr[1]), hdr[1])
	}

	// Drain BND.ADDR and BND.PORT.
	var discardLen int
	switch hdr[3] {
	case 0x01:
		discardLen = 4 + 2
	case 0x04:
		discardLen = 16 + 2
	case 0x03:
		var dlen [1]byte
		if _, err := io.ReadFull(conn, dlen[:]); err != nil {
			return fmt.Errorf("SOCKS5 read domain length: %w", err)
		}
		discardLen = int(dlen[0]) + 2
	default:
		return fmt.Errorf("SOCKS5 unknown reply address type 0x%02x", hdr[3])
	}
	if _, err := io.CopyN(io.Discard, conn, int64(discardLen)); err != nil {
		return fmt.Errorf("SOCKS5 read bound address: %w", err)
	}

	return nil
}

func socks5ReplyText(code byte) string {
	switch code {
	case 0x01:
		return "general SOCKS server failure"
	case 0x02:
		return "connection not allowed by ruleset"
	case 0x03:
		return "network unreachable"
	case 0x04:
		return "host unreachable"
	case 0x05:
		return "connection refused"
	case 0x06:
		return "TTL expired"
	case 0x07:
		return "command not supported"
	case 0x08:
		return "address type not supported"
	default:
		return "unknown error"
	}
}
