package nc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync/atomic"
)

const copyBufSize = 32 * 1024

type closeWriter interface {
	CloseWrite() error
}

// Run executes gonc using the given configuration and I/O streams.
// Returns 0 on success and 1 on failure.
func Run(ctx context.Context, cfg Config, stdin io.Reader, stdout, stderr io.Writer) int {
	errOut := newSyncWriter(stderr)
	verbose := func(format string, v ...any) {
		if cfg.Verbose {
			fmt.Fprintf(errOut, format, v...)
		}
	}

	var conn net.Conn
	var err error

	if cfg.Listen {
		verbose("Listening on %s...\n", cfg.Addr)
		var lc net.ListenConfig
		ln, err := lc.Listen(ctx, "tcp", cfg.Addr)
		if err != nil {
			if ctx.Err() != nil {
				return 0
			}
			fmt.Fprintf(errOut, "Can't listen on %s: %s\n", cfg.Addr, err)
			return 1
		}
		defer ln.Close()

		stopWatch := make(chan struct{})
		go func() {
			select {
			case <-ctx.Done():
				_ = ln.Close()
			case <-stopWatch:
			}
		}()

		conn, err = ln.Accept()
		close(stopWatch)
		if err != nil {
			if ctx.Err() != nil {
				return 0
			}
			fmt.Fprintf(errOut, "Can't accept on %s: %s\n", cfg.Addr, err)
			return 1
		}
		verbose("Accepted from %s\n", conn.RemoteAddr().String())
	} else {
		verbose("Connecting to %s...\n", cfg.Addr)
		dialer := net.Dialer{Timeout: cfg.Timeout}
		conn, err = dialer.DialContext(ctx, "tcp", cfg.Addr)
		if err != nil {
			if ctx.Err() != nil {
				return 0
			}
			fmt.Fprintf(errOut, "Can't connect to %s: %s\n", cfg.Addr, err)
			return 1
		}
		verbose("Connection to %s succeeded!\n", cfg.Addr)
	}

	if err := relayConn(ctx, cfg, conn, stdin, stdout, errOut); err != nil {
		fmt.Fprintf(errOut, "%s\n", err)
		return 1
	}
	return 0
}

// relayConn performs bidirectional relay between stdin/stdout and conn,
// enforcing OpenBSD nc termination semantics and reporting summaries to stderr.
func relayConn(ctx context.Context, cfg Config, conn net.Conn, stdin io.Reader, stdout, stderr io.Writer) error {
	peer := conn.RemoteAddr().String()

	var dumper *sharedHexDumper
	var txHex, rxHex *hexStream
	if cfg.Hexdump {
		dumper = newSharedHexDumper(stderr)
		txHex = dumper.NewStream('>')
		rxHex = dumper.NewStream('<')
	}

	txMeter := newMeter("to", peer, cfg.Checksum, txHex)
	rxMeter := newMeter("from", peer, cfg.Checksum, rxHex)

	var closing atomic.Bool
	closeConn := func() {
		closing.Store(true)
		_ = conn.Close()
	}

	stopCtxWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			closeConn()
		case <-stopCtxWatch:
		}
	}()

	rxDone := make(chan error, 1)
	go func() {
		buf := make([]byte, copyBufSize)
		dst := &meteredWriter{dst: stdout, meter: rxMeter}
		_, err := io.CopyBuffer(dst, conn, buf)
		rxDone <- err
	}()

	txDone := make(chan error, 1)
	go func() {
		buf := make([]byte, copyBufSize)
		dst := &meteredWriter{dst: conn, meter: txMeter}
		_, err := io.CopyBuffer(dst, stdin, buf)
		if err == nil && cfg.ShutdownOnEOF {
			if cw, ok := conn.(closeWriter); ok {
				_ = cw.CloseWrite()
			}
		}
		txDone <- err
	}()

	var relayErr error
	rxFinished := false
	txFinished := false

	for !rxFinished {
		if txFinished {
			err := <-rxDone
			rxFinished = true
			if err != nil && !closing.Load() && ctx.Err() == nil {
				relayErr = err
			}
			break
		}
		select {
		case err := <-rxDone:
			rxFinished = true
			if err != nil && !closing.Load() && ctx.Err() == nil {
				relayErr = err
			}
		case err := <-txDone:
			txFinished = true
			if err != nil && !closing.Load() && ctx.Err() == nil {
				relayErr = err
				closeConn()
			}
		}
	}

	close(stopCtxWatch)
	closeConn()

	// Drain rxDone if we broke out due to a tx error.
	if !rxFinished {
		<-rxDone
	}

	if dumper != nil {
		dumper.Close()
	}

	if cfg.Stats || cfg.Checksum {
		if line := txMeter.Snapshot().FormatSummary(cfg.Stats, cfg.Checksum); line != "" {
			fmt.Fprintln(stderr, line)
		}
		if line := rxMeter.Snapshot().FormatSummary(cfg.Stats, cfg.Checksum); line != "" {
			fmt.Fprintln(stderr, line)
		}
	}

	if errors.Is(relayErr, net.ErrClosed) && (closing.Load() || ctx.Err() != nil) {
		return nil
	}
	return relayErr
}
