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
	pump := newStdinPump(ctx, cfg, stdin)
	if cfg.Listen {
		return runListen(ctx, cfg, pump, stdout, errOut)
	}
	return runClient(ctx, cfg, pump, stdout, errOut)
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

// relayEndpoint describes the network side of one relay session.
type relayEndpoint struct {
	// label identifies the peer in --stats/--checksum output.
	label string
	// close closes the network side; it must unblock receive and send.
	close func() error
	// receive copies network data to out until EOF or error. out records rx bytes
	// and idle activity. A nil error means a clean end (EOF or -W limit reached).
	receive func(out io.Writer) error
	// send writes one stdin chunk to the network.
	send func(p []byte) (int, error)
	// closeWrite half-closes the network side for -N. It may be nil.
	closeWrite func()
	// ready, if not nil, delays sending stdin until it is closed (UDP listen waits for a peer).
	ready <-chan struct{}
}

// relaySession runs one bidirectional relay between the shared stdin pump/stdout and a
// network endpoint, enforcing OpenBSD nc termination semantics (-N, -q, -w, -d) and
// printing --stats/--checksum/--hexdump output to stderr.
func relaySession(ctx context.Context, cfg Config, ep relayEndpoint, pump *stdinPump, stdout, stderr io.Writer) error {
	relayCtx, cancelRelay := context.WithCancel(ctx)
	defer cancelRelay()

	var dumper *sharedHexDumper
	var txHex, rxHex *hexStream
	if cfg.Hexdump {
		dumper = newSharedHexDumper(stderr)
		txHex = dumper.NewStream('>')
		rxHex = dumper.NewStream('<')
	}
	txMeter := newMeter("to", ep.label, cfg.Checksum, txHex)
	rxMeter := newMeter("from", ep.label, cfg.Checksum, rxHex)

	var closing atomic.Bool
	var closeOnce sync.Once
	closeConn := func() {
		closing.Store(true)
		closeOnce.Do(func() { _ = ep.close() })
	}

	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-relayCtx.Done():
			closeConn()
		case <-stopWatch:
		}
	}()

	touch := startIdleTimer(cfg.Timeout, closeConn, stopWatch)

	rxDone := make(chan error, 1)
	go func() {
		var out io.Writer = &meteredWriter{dst: stdout, meter: rxMeter}
		if touch != nil {
			out = &activityWriter{dst: out, onWrite: touch}
		}
		rxDone <- ep.receive(out)
	}()

	var txDone chan error
	if pump != nil {
		txDone = make(chan error, 1)
		go func() {
			txDone <- sendStdin(relayCtx, cfg, ep, pump, txMeter, touch)
		}()
	}

	var quitTimer *time.Timer
	var quitCh <-chan time.Time
	var relayErr error
	recordErr := func(err error) {
		if err != nil && relayErr == nil && !closing.Load() && relayCtx.Err() == nil && !errors.Is(err, context.Canceled) {
			relayErr = err
		}
	}

	txFinished := txDone == nil
	for rxFinished := false; !rxFinished; {
		var txCh chan error
		if !txFinished {
			txCh = txDone
		}
		select {
		case err := <-rxDone:
			rxFinished = true
			recordErr(err)
		case err := <-txCh:
			txFinished = true
			if err != nil {
				recordErr(err)
				closeConn()
			} else if cfg.QuitAfterEOF && !cfg.QuitWaitForever {
				if cfg.QuitDelay == 0 {
					closeConn()
				} else {
					quitTimer = time.NewTimer(cfg.QuitDelay)
					quitCh = quitTimer.C
				}
			}
		case <-quitCh:
			closeConn()
			quitCh = nil
		}
	}

	if quitTimer != nil {
		quitTimer.Stop()
	}
	cancelRelay()
	close(stopWatch)
	closeConn()
	// Wait for the sender so that only one connection consumes the stdin pump at a time.
	if !txFinished {
		<-txDone
	}

	if dumper != nil {
		dumper.Close()
	}
	if cfg.Stats || cfg.Checksum {
		for _, m := range []*Meter{txMeter, rxMeter} {
			if line := m.Snapshot().FormatSummary(cfg.Stats, cfg.Checksum); line != "" {
				fmt.Fprintln(stderr, line)
			}
		}
	}

	if errors.Is(relayErr, net.ErrClosed) && (closing.Load() || ctx.Err() != nil) {
		return nil
	}
	return relayErr
}

// startIdleTimer implements -w for established connections: when neither direction
// moves data for timeout, onIdle is called. It returns the activity callback, or nil
// when no timeout is set.
func startIdleTimer(timeout time.Duration, onIdle func(), stop <-chan struct{}) func() {
	if timeout <= 0 {
		return nil
	}
	act := make(chan struct{}, 1)
	go func() {
		timer := time.NewTimer(timeout)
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
				timer.Reset(timeout)
			case <-timer.C:
				onIdle()
				return
			case <-stop:
				return
			}
		}
	}()
	return func() {
		select {
		case act <- struct{}{}:
		default:
		}
	}
}

// sendStdin copies chunks from the shared stdin pump to the endpoint until stdin ends
// (nil error, followed by -N half-close) or the session ends (context error).
// An unwritten tail is returned to the pump for the next connection.
func sendStdin(ctx context.Context, cfg Config, ep relayEndpoint, pump *stdinPump, m *Meter, touch func()) error {
	if ep.ready != nil {
		select {
		case <-ep.ready:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	for {
		chunk, ok, err := pump.next(ctx)
		if !ok {
			if err == nil && cfg.ShutdownOnEOF && ep.closeWrite != nil {
				ep.closeWrite()
			}
			return err
		}
		n, werr := ep.send(chunk)
		if n > 0 {
			m.Record(chunk[:n])
			if touch != nil {
				touch()
			}
		}
		if werr == nil && n < len(chunk) {
			werr = io.ErrShortWrite
		}
		if werr != nil {
			pump.unread(chunk[n:])
			return werr
		}
	}
}

// relayConn relays between stdin/stdout and a connected stream or datagram socket.
func relayConn(ctx context.Context, cfg Config, conn net.Conn, pump *stdinPump, stdout, stderr io.Writer) error {
	label := conn.RemoteAddr().String()
	if label == "" {
		label = conn.LocalAddr().String()
	}
	bufSize := copyBufSize
	if cfg.UDP {
		bufSize = udpBufSize
	}

	ep := relayEndpoint{
		label: label,
		close: conn.Close,
		send:  conn.Write,
		receive: func(out io.Writer) error {
			buf := make([]byte, bufSize)
			if !(cfg.UDP && cfg.RecvLimit > 0) {
				_, err := io.CopyBuffer(out, conn, buf)
				return err
			}
			for packets := 0; ; {
				n, rerr := conn.Read(buf)
				if n > 0 {
					if _, werr := out.Write(buf[:n]); werr != nil {
						return werr
					}
					if packets++; packets >= cfg.RecvLimit {
						return nil
					}
				}
				if rerr != nil {
					if errors.Is(rerr, io.EOF) {
						return nil
					}
					return rerr
				}
			}
		},
	}
	if cw, ok := conn.(closeWriter); ok {
		ep.closeWrite = func() { _ = cw.CloseWrite() }
	}
	return relaySession(ctx, cfg, ep, pump, stdout, stderr)
}

// relayPacketConn relays datagrams for UDP/unixgram listen mode (-l -u).
// Without -k, it locks onto the first peer that sends a datagram (matching OpenBSD nc).
// With -k, it accepts datagrams from any peer and sends stdin to the most recent peer.
func relayPacketConn(ctx context.Context, cfg Config, pc net.PacketConn, pump *stdinPump, stdout, stderr io.Writer) error {
	var peerMu sync.Mutex
	var peerAddr net.Addr
	peerReady := make(chan struct{})

	ep := relayEndpoint{
		label: pc.LocalAddr().String(),
		close: pc.Close,
		ready: peerReady,
		send: func(p []byte) (int, error) {
			peerMu.Lock()
			dst := peerAddr
			peerMu.Unlock()
			return pc.WriteTo(p, dst)
		},
		receive: func(out io.Writer) error {
			buf := make([]byte, udpBufSize)
			for packets := 0; ; {
				n, from, err := pc.ReadFrom(buf)
				if n > 0 && acceptPeer(cfg, &peerMu, &peerAddr, from, peerReady, stderr) {
					if _, werr := out.Write(buf[:n]); werr != nil {
						return werr
					}
					if packets++; cfg.RecvLimit > 0 && packets >= cfg.RecvLimit {
						return nil
					}
				}
				if err != nil {
					return err
				}
			}
		},
	}
	return relaySession(ctx, cfg, ep, pump, stdout, stderr)
}

// acceptPeer applies the UDP listen peer rules and reports whether a datagram from
// "from" should be delivered. The first accepted peer closes ready.
func acceptPeer(cfg Config, mu *sync.Mutex, peer *net.Addr, from net.Addr, ready chan struct{}, stderr io.Writer) bool {
	mu.Lock()
	defer mu.Unlock()
	switch {
	case *peer == nil:
		*peer = from
		if cfg.Verbose >= 1 {
			fmt.Fprintf(stderr, "Connection received on %s\n", from.String())
		}
		close(ready)
	case cfg.KeepOpen:
		*peer = from
	case from.String() != (*peer).String():
		// Without -k, ignore datagrams from other peers once locked on.
		return false
	}
	return true
}
