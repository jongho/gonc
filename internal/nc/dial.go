package nc

import (
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"strconv"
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
	var addr string
	if cfg.Unix {
		addr = cfg.UnixPath
	} else {
		addr = net.JoinHostPort(cfg.Host, strconv.Itoa(port))
	}

	return dialer.DialContext(ctx, network, addr)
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

func runClient(ctx context.Context, cfg Config, stdin io.Reader, stdout, stderr io.Writer) int {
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
		if err := relayConn(ctx, cfg, conn, stdin, stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "%s\n", err)
			return 1
		}
		return 0
	}

	proto := cfg.portLookupProto()
	ports := orderedPorts(cfg.Ports, cfg.Randomize)
	exitCode := 0
	for idx, port := range ports {
		if idx > 0 && cfg.Interval > 0 {
			if err := sleepContext(ctx, cfg.Interval); err != nil {
				return exitCode
			}
		}
		conn, err := dialTarget(ctx, cfg, port)
		if err != nil {
			if ctx.Err() != nil {
				return exitCode
			}
			fmt.Fprintf(stderr, "Can't connect to %s %d: %s\n", cfg.Host, port, err)
			exitCode = 1
			continue
		}
		if cfg.Verbose >= 1 {
			fmt.Fprintf(stderr, "Connection to %s %d port [%s/*] succeeded!\n", cfg.Host, port, proto)
		}
		if cfg.Verbose >= 2 {
			fmt.Fprintf(stderr, "Local %s -> Remote %s\n", conn.LocalAddr(), conn.RemoteAddr())
		}
		if err := relayConn(ctx, cfg, conn, stdin, stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "%s\n", err)
			exitCode = 1
		}
		if ctx.Err() != nil {
			break
		}
	}
	return exitCode
}
