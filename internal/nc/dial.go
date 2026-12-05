package nc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
)

func buildDialer(cfg Config) (*net.Dialer, error) {
	d := &net.Dialer{
		Timeout: cfg.Timeout,
		Control: makeSocketControl(cfg),
	}
	if cfg.SourceAddr == "" && cfg.SourcePort == "" {
		return d, nil
	}

	network := cfg.networkName()
	switch {
	case cfg.Unix:
		if cfg.SourceAddr != "" {
			d.LocalAddr = &net.UnixAddr{Name: cfg.SourceAddr, Net: network}
		}
	case cfg.UDP:
		laddr, err := net.ResolveUDPAddr(network, net.JoinHostPort(cfg.SourceAddr, cfg.SourcePort))
		if err != nil {
			return nil, fmt.Errorf("invalid local UDP address: %w", err)
		}
		d.LocalAddr = laddr
	default:
		laddr, err := net.ResolveTCPAddr(network, net.JoinHostPort(cfg.SourceAddr, cfg.SourcePort))
		if err != nil {
			return nil, fmt.Errorf("invalid local TCP address: %w", err)
		}
		d.LocalAddr = laddr
	}
	return d, nil
}

func dialTarget(ctx context.Context, cfg Config, port int) (net.Conn, error) {
	if cfg.ProxyAddr != "" {
		return dialViaProxy(ctx, cfg, cfg.Host, port)
	}

	dialer, err := buildDialer(cfg)
	if err != nil {
		return nil, err
	}

	network := cfg.networkName()
	if !cfg.Unix {
		return dialer.DialContext(ctx, network, net.JoinHostPort(cfg.Host, strconv.Itoa(port)))
	}

	// A unixgram client needs its own bound path, or the server cannot send replies
	// (OpenBSD nc creates a temporary socket for -uU as well).
	tempPath := ""
	if cfg.UDP && dialer.LocalAddr == nil {
		tempPath = filepath.Join(os.TempDir(), fmt.Sprintf("gonc-%d-%08x.sock", os.Getpid(), rand.Uint32()))
		dialer.LocalAddr = &net.UnixAddr{Name: tempPath, Net: network}
	}
	conn, err := dialer.DialContext(ctx, network, cfg.UnixPath)
	if tempPath == "" {
		return conn, err
	}
	if err != nil {
		_ = os.Remove(tempPath)
		return nil, err
	}
	return &unlinkOnClose{Conn: conn, path: tempPath}, nil
}

// unlinkOnClose removes a temporary unix socket path when the connection is closed.
type unlinkOnClose struct {
	net.Conn
	path string
	once sync.Once
}

func (c *unlinkOnClose) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { _ = os.Remove(c.path) })
	return err
}

// isResolveError reports whether err is a name resolution failure, which nc always reports.
func isResolveError(err error) bool {
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr)
}

func orderedPorts(ports []int, randomize bool) []int {
	if !randomize || len(ports) <= 1 {
		return ports
	}
	out := append([]int(nil), ports...)
	rand.Shuffle(len(out), func(i, j int) {
		out[i], out[j] = out[j], out[i]
	})
	return out
}

func runClient(ctx context.Context, cfg Config, pump *stdinPump, stdout, stderr io.Writer) int {
	if cfg.Unix {
		conn, err := dialTarget(ctx, cfg, 0)
		if err != nil {
			if ctx.Err() != nil {
				return 0
			}
			fmt.Fprintf(stderr, "Can't connect to %s: %s\n", cfg.UnixPath, err)
			return 1
		}
		if cfg.Verbose >= 1 {
			fmt.Fprintf(stderr, "Connection to %s succeeded!\n", cfg.UnixPath)
		}
		if err := relayConn(ctx, cfg, conn, pump, stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "%s\n", err)
			return 1
		}
		return 0
	}

	// Like OpenBSD nc, succeed when at least one port connected; a failed relay still fails.
	proto := cfg.portLookupProto()
	ports := orderedPorts(cfg.Ports, cfg.Randomize)
	connected := false
	relayFailed := false
	exitCode := func() int {
		if connected && !relayFailed {
			return 0
		}
		return 1
	}
	for idx, port := range ports {
		if idx > 0 && cfg.Interval > 0 {
			if err := sleepContext(ctx, cfg.Interval); err != nil {
				return exitCode()
			}
		}
		conn, err := dialTarget(ctx, cfg, port)
		if err != nil {
			if ctx.Err() != nil {
				return exitCode()
			}
			// Like OpenBSD nc, a refused or timed-out port is only reported with -v;
			// name resolution and proxy failures are always reported.
			if cfg.Verbose >= 1 || cfg.ProxyAddr != "" || isResolveError(err) {
				fmt.Fprintf(stderr, "connect to %s port %d (%s) failed: %s\n", cfg.Host, port, proto, err)
			}
			continue
		}
		connected = true
		if cfg.Verbose >= 1 {
			fmt.Fprintf(stderr, "Connection to %s %d port [%s/*] succeeded!\n", cfg.Host, port, proto)
		}
		if cfg.Verbose >= 2 {
			fmt.Fprintf(stderr, "Local %s -> Remote %s\n", conn.LocalAddr(), conn.RemoteAddr())
		}
		if err := relayConn(ctx, cfg, conn, pump, stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "%s\n", err)
			relayFailed = true
		}
		if ctx.Err() != nil {
			break
		}
	}
	return exitCode()
}
