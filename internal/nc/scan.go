package nc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

const defaultUDPProbeWait = 200 * time.Millisecond

func runScan(ctx context.Context, cfg Config, stderr io.Writer) int {
	if cfg.Unix {
		conn, err := dialTarget(ctx, cfg, 0)
		if err != nil {
			if cfg.Verbose >= 1 && ctx.Err() == nil {
				fmt.Fprintf(stderr, "connect to %s failed: %s\n", cfg.UnixPath, err)
			}
			return 1
		}
		_ = conn.Close()
		if cfg.Verbose >= 1 {
			fmt.Fprintf(stderr, "Connection to %s succeeded!\n", cfg.UnixPath)
		}
		return 0
	}

	proto := cfg.portLookupProto()
	ports := orderedPorts(cfg.Ports, cfg.Randomize)
	anyOpen := false

	for idx, port := range ports {
		if idx > 0 && cfg.Interval > 0 {
			if err := sleepContext(ctx, cfg.Interval); err != nil {
				break
			}
		}
		if ctx.Err() != nil {
			break
		}

		if cfg.UDP {
			open, err := probeUDP(ctx, cfg, port)
			if open {
				anyOpen = true
				if cfg.Verbose >= 1 {
					fmt.Fprintf(stderr, "Connection to %s %d port [%s/*] succeeded! (estimated open)\n", cfg.Host, port, proto)
				}
			} else if cfg.Verbose >= 1 && err != nil && ctx.Err() == nil {
				fmt.Fprintf(stderr, "connect to %s port %d (%s) failed: %s\n", cfg.Host, port, proto, err)
			}
			continue
		}

		conn, err := dialTarget(ctx, cfg, port)
		if err != nil {
			if cfg.Verbose >= 1 && ctx.Err() == nil {
				fmt.Fprintf(stderr, "connect to %s port %d (%s) failed: %s\n", cfg.Host, port, proto, err)
			}
			continue
		}
		_ = conn.Close()
		anyOpen = true
		if cfg.Verbose >= 1 {
			fmt.Fprintf(stderr, "Connection to %s %d port [%s/*] succeeded!\n", cfg.Host, port, proto)
		}
	}

	if anyOpen {
		return 0
	}
	return 1
}

// probeUDP performs a best-effort UDP reachability probe.
// Because UDP is connectionless, absence of an ICMP Port Unreachable error is treated as estimated open.
func probeUDP(ctx context.Context, cfg Config, port int) (bool, error) {
	conn, err := dialTarget(ctx, cfg, port)
	if err != nil {
		return false, err
	}
	defer conn.Close()

	wait := udpProbeWait(cfg.Timeout)

	if _, err := conn.Write([]byte{0}); err != nil {
		return false, err
	}

	_ = conn.SetReadDeadline(time.Now().Add(wait))
	buf := make([]byte, 1)
	_, err = conn.Read(buf)
	if err == nil {
		return true, nil
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true, nil
	}
	// ICMP port unreachable (ECONNREFUSED) and other errors mean closed.
	return false, err
}

// udpProbeWait is how long a UDP probe waits for an ICMP error: -w when given,
// otherwise a short default.
func udpProbeWait(timeout time.Duration) time.Duration {
	if timeout > 0 {
		return timeout
	}
	return defaultUDPProbeWait
}
