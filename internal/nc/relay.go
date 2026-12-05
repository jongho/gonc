package nc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"time"
)

const defaultBufSize = 4 * 1024 * 1024

type copyResult struct {
	err error
	str string
}

type nopWriteCloser struct {
	io.Writer
}

func (nopWriteCloser) Close() error { return nil }

// Run executes gonc using the given configuration and I/O streams.
func Run(_ context.Context, cfg Config, stdin io.Reader, stdout, stderr io.Writer) int {
	verbose := func(format string, v ...any) {
		if cfg.Verbose {
			fmt.Fprintf(stderr, format, v...)
		}
	}

	var conn net.Conn
	var err error
	ch := make(chan copyResult, 2)

	if cfg.Listen {
		verbose("Listening on %s...\n", cfg.Addr)
		ln, err := net.Listen("tcp", cfg.Addr)
		if err != nil {
			fmt.Fprintf(stderr, "Can't listen on %s: %s\n", cfg.Addr, err)
			return 1
		}
		defer ln.Close()

		conn, err = ln.Accept()
		if err != nil {
			fmt.Fprintf(stderr, "Can't accept on %s: %s\n", cfg.Addr, err)
			return 1
		}
		peer := conn.RemoteAddr().String()
		verbose("Accepted from %s\n", peer)

		go countingIO(cfg, peer, conn, stdout, stderr, "from", ch)
		go countingIO(cfg, peer, stdin, conn, stderr, "to", ch)
	} else {
		verbose("Connecting to %s...\n", cfg.Addr)
		if cfg.Timeout == 0 {
			conn, err = net.Dial("tcp", cfg.Addr)
		} else {
			conn, err = net.DialTimeout("tcp", cfg.Addr, cfg.Timeout)
		}
		if err != nil {
			fmt.Fprintf(stderr, "Can't connect to %s: %s\n", cfg.Addr, err)
			return 1
		}
		verbose("Connection to %s succeeded!\n", cfg.Addr)

		peer := conn.RemoteAddr().String()
		go countingIO(cfg, peer, stdin, conn, stderr, "to", ch)
		go countingIO(cfg, peer, conn, stdout, stderr, "from", ch)
	}

	var results [2]copyResult
	for i := 0; i < 2; i++ {
		results[i] = <-ch
	}
	close(ch)
	_ = conn.Close()

	errCode := 0
	for _, r := range results {
		if r.err != nil {
			fmt.Fprintf(stderr, "%s", r.err)
			errCode++
		} else if r.str != "" {
			fmt.Fprintf(stdout, "%s", r.str)
		}
	}
	return errCode
}

func countingIO(cfg Config, addr string, rd io.Reader, wr io.Writer, stderr io.Writer, dir string, ch chan<- copyResult) {
	var n uint64
	var dumper io.WriteCloser

	h := sha256.New()
	b := make([]byte, defaultBufSize)

	if cfg.Hexdump {
		dumper = hex.Dumper(stderr)
	} else {
		dumper = nopWriteCloser{io.Discard}
	}

	var tot time.Duration
	st := time.Now()
	for {
		m, err := rd.Read(b)
		if m == 0 || err == io.EOF {
			break
		} else if err != nil {
			if cfg.Verbose {
				fmt.Fprintf(stderr, "%s %s: ERROR %s\n", dir, addr, err)
			}
			ch <- copyResult{err: err}
			return
		}

		n += uint64(m)
		z, err := wr.Write(b[:m])
		if err != nil {
			ch <- copyResult{err: err}
			return
		}
		if m != z {
			ch <- copyResult{
				err: fmt.Errorf("partial write %s %s: exp %d, saw %d", dir, addr, m, z),
			}
			return
		}

		en := time.Now()
		tot += en.Sub(st)
		st = en

		h.Write(b[:m])
		_, _ = dumper.Write(b[:m])
	}

	_ = dumper.Close()

	var msg string
	if cfg.Stats {
		if cfg.Verbose {
			fmt.Fprintf(stderr, "%d bytes %s %s in %3.2f s\n", n, dir, addr, float64(tot)/1.0e9)
		}
		sz, units := human(n)
		speed := (sz * float64(time.Second)) / float64(tot)
		msg += fmt.Sprintf("%4.1f %s (%4.1f %s/s) %s %s", sz, units, speed, units, dir, addr)
	}
	if cfg.Checksum {
		if len(msg) > 0 {
			msg += " "
		}
		msg += fmt.Sprintf("(%x)", h.Sum(nil))
	}

	ch <- copyResult{err: nil, str: msg}
}
