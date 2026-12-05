//go:build windows

package nc

import (
	"fmt"
	"net"
	"net/netip"
	"strings"
	"syscall"
)

func makeSocketControl(cfg Config) func(network, address string, c syscall.RawConn) error {
	if cfg.RecvBuf == 0 && cfg.SendBuf == 0 && !cfg.HasTOS && cfg.TTL == 0 {
		return nil
	}
	return func(network, address string, rawConn syscall.RawConn) error {
		if strings.HasPrefix(network, "unix") {
			return nil
		}

		isV6 := isIPv6Socket(network, address)
		var sockErr error
		err := rawConn.Control(func(fd uintptr) {
			h := syscall.Handle(fd)
			if cfg.RecvBuf > 0 {
				if e := syscall.SetsockoptInt(h, syscall.SOL_SOCKET, syscall.SO_RCVBUF, cfg.RecvBuf); e != nil {
					sockErr = fmt.Errorf("set SO_RCVBUF (%d): %w", cfg.RecvBuf, e)
					return
				}
			}
			if cfg.SendBuf > 0 {
				if e := syscall.SetsockoptInt(h, syscall.SOL_SOCKET, syscall.SO_SNDBUF, cfg.SendBuf); e != nil {
					sockErr = fmt.Errorf("set SO_SNDBUF (%d): %w", cfg.SendBuf, e)
					return
				}
			}
			if cfg.HasTOS && !isV6 {
				if e := syscall.SetsockoptInt(h, syscall.IPPROTO_IP, syscall.IP_TOS, cfg.TOS); e != nil {
					sockErr = fmt.Errorf("set IP_TOS (0x%02x): %w", cfg.TOS, e)
					return
				}
			}
			if cfg.TTL > 0 {
				if isV6 {
					if e := syscall.SetsockoptInt(h, syscall.IPPROTO_IPV6, syscall.IPV6_UNICAST_HOPS, cfg.TTL); e != nil {
						sockErr = fmt.Errorf("set IPV6_UNICAST_HOPS (%d): %w", cfg.TTL, e)
						return
					}
				} else {
					if e := syscall.SetsockoptInt(h, syscall.IPPROTO_IP, syscall.IP_TTL, cfg.TTL); e != nil {
						sockErr = fmt.Errorf("set IP_TTL (%d): %w", cfg.TTL, e)
						return
					}
				}
			}
		})
		if err != nil {
			return err
		}
		return sockErr
	}
}

func isIPv6Socket(network, address string) bool {
	if strings.HasSuffix(network, "4") {
		return false
	}
	if strings.HasSuffix(network, "6") {
		return true
	}
	if h, _, err := net.SplitHostPort(address); err == nil && h != "" {
		if addr, err := netip.ParseAddr(h); err == nil {
			return addr.Is6() && !addr.Is4In6()
		}
	}
	return false
}
