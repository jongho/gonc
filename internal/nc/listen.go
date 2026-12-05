package nc

import (
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
)

func runListen(ctx context.Context, cfg Config, stdin io.Reader, stdout, stderr io.Writer) int {
	if cfg.UDP {
		return runListenPacket(ctx, cfg, stdin, stdout, stderr)
	}
	return runListenStream(ctx, cfg, stdin, stdout, stderr)
}

func listenAddress(cfg Config) string {
	if cfg.Unix {
		return cfg.UnixPath
	}
	return net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Ports[0]))
}

func runListenStream(ctx context.Context, cfg Config, stdin io.Reader, stdout, stderr io.Writer) int {
	network := cfg.networkName()
	addr := listenAddress(cfg)

	lc := net.ListenConfig{Control: makeSocketControl(cfg)}
	ln, err := lc.Listen(ctx, network, addr)
	if err != nil {
		if ctx.Err() != nil {
			return 0
		}
		fmt.Fprintf(stderr, "Can't listen on %s: %s\n", addr, err)
		return 1
	}
	defer ln.Close()

	if cfg.Verbose >= 1 {
		fmt.Fprintf(stderr, "Listening on %s\n", ln.Addr().String())
	}

	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = ln.Close()
		case <-stopWatch:
		}
	}()
	defer close(stopWatch)

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return 0
			}
			fmt.Fprintf(stderr, "Can't accept on %s: %s\n", addr, err)
			return 1
		}

		if cfg.Verbose >= 1 {
			fmt.Fprintf(stderr, "Connection received on %s\n", conn.RemoteAddr().String())
		}

		if err := relayConn(ctx, cfg, conn, stdin, stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "%s\n", err)
			if !cfg.KeepOpen {
				return 1
			}
		}

		if !cfg.KeepOpen || ctx.Err() != nil {
			return 0
		}
	}
}

func runListenPacket(ctx context.Context, cfg Config, stdin io.Reader, stdout, stderr io.Writer) int {
	network := cfg.networkName()
	addr := listenAddress(cfg)

	lc := net.ListenConfig{Control: makeSocketControl(cfg)}
	pc, err := lc.ListenPacket(ctx, network, addr)
	if err != nil {
		if ctx.Err() != nil {
			return 0
		}
		fmt.Fprintf(stderr, "Can't listen on %s: %s\n", addr, err)
		return 1
	}

	if cfg.Verbose >= 1 {
		fmt.Fprintf(stderr, "Listening on %s (%s)\n", pc.LocalAddr().String(), network)
	}

	if err := relayPacketConn(ctx, cfg, pc, stdin, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "%s\n", err)
		return 1
	}
	return 0
}
