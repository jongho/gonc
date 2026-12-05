package nc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	copyBufSize = 32 * 1024
	udpBufSize  = 64 * 1024
)

type closeWriter interface {
	CloseWrite() error
}

// Run executes gonc using the given configuration and I/O streams.
// Returns 0 on success and 1 on failure.
func Run(ctx context.Context, cfg Config, stdin io.Reader, stdout, stderr io.Writer) int {
	errOut := newSyncWriter(stderr)

	if cfg.ZeroIO {
		return runScan(ctx, cfg, errOut)
	}
	if cfg.Listen {
		return runListen(ctx, cfg, stdin, stdout, errOut)
	}
	return runClient(ctx, cfg, stdin, stdout, errOut)
}

func wrapStdin(ctx context.Context, cfg Config, stdin io.Reader) io.Reader {
	r := stdin
	if cfg.CRLF {
		r = newCRLFReader(r)
	}
	if cfg.Interval > 0 {
		r = newIntervalReader(ctx, r, cfg.Interval)
	}
	return r
}

type activityWriter struct {
	dst     io.Writer
	onWrite func()
}

func (w *activityWriter) Write(p []byte) (int, error) {
	n, err := w.dst.Write(p)
	if n > 0 && w.onWrite != nil {
		w.onWrite()
	}
	return n, err
}

// relayConn performs bidirectional relay between stdin/stdout and conn,
// enforcing OpenBSD nc termination semantics (-N, -q, -w, -d, -C, -i) and reporting summaries to stderr.
func relayConn(ctx context.Context, cfg Config, conn net.Conn, stdin io.Reader, stdout, stderr io.Writer) error {
	peer := conn.RemoteAddr().String()
	if peer == "" {
		peer = conn.LocalAddr().String()
	}

	relayCtx, cancelRelay := context.WithCancel(ctx)
	defer cancelRelay()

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

	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-relayCtx.Done():
			closeConn()
		case <-stopWatch:
		}
	}()

	var touch func()
	if cfg.Timeout > 0 {
		act := make(chan struct{}, 1)
		touch = func() {
			select {
			case act <- struct{}{}:
			default:
			}
		}
		go func() {
			timer := time.NewTimer(cfg.Timeout)
			defer timer.Stop()
			for {
				select {
				case <-act:
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					timer.Reset(cfg.Timeout)
				case <-timer.C:
					closeConn()
					return
				case <-stopWatch:
					return
				}
			}
		}()
	}

	bufSize := copyBufSize
	if cfg.UDP {
		bufSize = udpBufSize
	}

	rxDone := make(chan error, 1)
	go func() {
		buf := make([]byte, bufSize)
		var dst io.Writer = &meteredWriter{dst: stdout, meter: rxMeter}
		if touch != nil {
			dst = &activityWriter{dst: dst, onWrite: touch}
		}
		if cfg.UDP && cfg.RecvLimit > 0 {
			packets := 0
			for {
				n, rerr := conn.Read(buf)
				if n > 0 {
					if _, werr := dst.Write(buf[:n]); werr != nil {
						rxDone <- werr
						return
					}
					packets++
					if packets >= cfg.RecvLimit {
						rxDone <- nil
						return
					}
				}
				if rerr != nil {
					if errors.Is(rerr, io.EOF) {
						rxDone <- nil
						return
					}
					rxDone <- rerr
					return
				}
			}
		}
		_, err := io.CopyBuffer(dst, conn, buf)
		rxDone <- err
	}()

	var txDone chan error
	if !cfg.DetachStdin && stdin != nil {
		txDone = make(chan error, 1)
		txReader := wrapStdin(relayCtx, cfg, stdin)
		go func() {
			buf := make([]byte, bufSize)
			var dst io.Writer = &meteredWriter{dst: conn, meter: txMeter}
			if touch != nil {
				dst = &activityWriter{dst: dst, onWrite: touch}
			}
			_, err := io.CopyBuffer(dst, txReader, buf)
			if err == nil && cfg.ShutdownOnEOF {
				if cw, ok := conn.(closeWriter); ok {
					_ = cw.CloseWrite()
				}
			}
			txDone <- err
		}()
	}

	var quitTimer *time.Timer
	var quitCh <-chan time.Time

	var relayErr error
	rxFinished := false
	txFinished := txDone == nil

	for !rxFinished {
		if txFinished {
			select {
			case err := <-rxDone:
				rxFinished = true
				if err != nil && !closing.Load() && relayCtx.Err() == nil {
					relayErr = err
				}
			case <-quitCh:
				closeConn()
				quitCh = nil
			}
			continue
		}

		select {
		case err := <-rxDone:
			rxFinished = true
			if err != nil && !closing.Load() && relayCtx.Err() == nil {
				relayErr = err
			}
		case err := <-txDone:
			txFinished = true
			if err != nil && !closing.Load() && relayCtx.Err() == nil && !errors.Is(err, context.Canceled) {
				relayErr = err
				closeConn()
			} else if err == nil && cfg.QuitAfterEOF && !cfg.QuitWaitForever {
				if cfg.QuitDelay == 0 {
					closeConn()
				} else {
					quitTimer = time.NewTimer(cfg.QuitDelay)
					quitCh = quitTimer.C
				}
			}
		}
	}

	if quitTimer != nil {
		quitTimer.Stop()
	}
	cancelRelay()
	close(stopWatch)
	closeConn()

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

// relayPacketConn relays datagrams for UDP/unixgram listen mode (-l -u).
// Without -k, it locks onto the first peer that sends a datagram (matching OpenBSD nc).
// With -k, it accepts datagrams from any peer and sends stdin to the most recent peer.
func relayPacketConn(ctx context.Context, cfg Config, pc net.PacketConn, stdin io.Reader, stdout, stderr io.Writer) error {
	relayCtx, cancelRelay := context.WithCancel(ctx)
	defer cancelRelay()

	var dumper *sharedHexDumper
	var txHex, rxHex *hexStream
	if cfg.Hexdump {
		dumper = newSharedHexDumper(stderr)
		txHex = dumper.NewStream('>')
		rxHex = dumper.NewStream('<')
	}

	localLabel := pc.LocalAddr().String()
	txMeter := newMeter("to", localLabel, cfg.Checksum, txHex)
	rxMeter := newMeter("from", localLabel, cfg.Checksum, rxHex)

	var closing atomic.Bool
	closeConn := func() {
		closing.Store(true)
		_ = pc.Close()
	}

	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-relayCtx.Done():
			closeConn()
		case <-stopWatch:
		}
	}()

	var touch func()
	if cfg.Timeout > 0 {
		act := make(chan struct{}, 1)
		touch = func() {
			select {
			case act <- struct{}{}:
			default:
			}
		}
		go func() {
			timer := time.NewTimer(cfg.Timeout)
			defer timer.Stop()
			for {
				select {
				case <-act:
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					timer.Reset(cfg.Timeout)
				case <-timer.C:
					closeConn()
					return
				case <-stopWatch:
					return
				}
			}
		}()
	}

	var peerMu sync.Mutex
	var peerAddr net.Addr
	peerReady := make(chan struct{})
	var peerOnce sync.Once

	rxDone := make(chan error, 1)
	go func() {
		buf := make([]byte, udpBufSize)
		packets := 0
		for {
			n, from, err := pc.ReadFrom(buf)
			if n > 0 {
				peerMu.Lock()
				if peerAddr == nil {
					peerAddr = from
					if cfg.Verbose >= 1 {
						fmt.Fprintf(stderr, "Connection received on %s\n", from.String())
					}
					peerOnce.Do(func() { close(peerReady) })
				} else if cfg.KeepOpen {
					peerAddr = from
				} else if from.String() != peerAddr.String() {
					// Without -k, ignore datagrams from other peers once locked on.
					peerMu.Unlock()
					if err != nil {
						rxDone <- err
						return
					}
					continue
				}
				peerMu.Unlock()

				written, werr := stdout.Write(buf[:n])
				if written > 0 {
					rxMeter.Record(buf[:written])
					if touch != nil {
						touch()
					}
				}
				if werr != nil {
					rxDone <- werr
					return
				}
				packets++
				if cfg.RecvLimit > 0 && packets >= cfg.RecvLimit {
					rxDone <- nil
					return
				}
			}
			if err != nil {
				rxDone <- err
				return
			}
		}
	}()

	var txDone chan error
	if !cfg.DetachStdin && stdin != nil {
		txDone = make(chan error, 1)
		txReader := wrapStdin(relayCtx, cfg, stdin)
		go func() {
			// Wait until at least one peer has contacted us (or relay ends).
			select {
			case <-peerReady:
			case <-relayCtx.Done():
				txDone <- nil
				return
			case <-stopWatch:
				txDone <- nil
				return
			}

			buf := make([]byte, udpBufSize)
			for {
				n, rerr := txReader.Read(buf)
				if n > 0 {
					peerMu.Lock()
					dst := peerAddr
					peerMu.Unlock()
					if dst != nil {
						written, werr := pc.WriteTo(buf[:n], dst)
						if written > 0 {
							txMeter.Record(buf[:written])
							if touch != nil {
								touch()
							}
						}
						if werr != nil {
							txDone <- werr
							return
						}
					}
				}
				if rerr != nil {
					if errors.Is(rerr, io.EOF) {
						txDone <- nil
						return
					}
					txDone <- rerr
					return
				}
			}
		}()
	}

	var quitTimer *time.Timer
	var quitCh <-chan time.Time

	var relayErr error
	rxFinished := false
	txFinished := txDone == nil

	for !rxFinished {
		if txFinished {
			select {
			case err := <-rxDone:
				rxFinished = true
				if err != nil && !closing.Load() && relayCtx.Err() == nil {
					relayErr = err
				}
			case <-quitCh:
				closeConn()
				quitCh = nil
			}
			continue
		}

		select {
		case err := <-rxDone:
			rxFinished = true
			if err != nil && !closing.Load() && relayCtx.Err() == nil {
				relayErr = err
			}
		case err := <-txDone:
			txFinished = true
			if err != nil && !closing.Load() && relayCtx.Err() == nil && !errors.Is(err, context.Canceled) {
				relayErr = err
				closeConn()
			} else if err == nil && cfg.QuitAfterEOF && !cfg.QuitWaitForever {
				if cfg.QuitDelay == 0 {
					closeConn()
				} else {
					quitTimer = time.NewTimer(cfg.QuitDelay)
					quitCh = quitTimer.C
				}
			}
		}
	}

	if quitTimer != nil {
		quitTimer.Stop()
	}
	cancelRelay()
	close(stopWatch)
	closeConn()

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
