package nc

import (
	"context"
	"errors"
	"io"
	"sync"
)

// stdinPump reads stdin in a single goroutine for the whole gonc run and hands
// chunks to whichever connection is currently active.
//
// Reading stdin cannot be interrupted, so a per-connection reader goroutine would
// outlive its connection and steal input meant for the next one (-l -k). With a
// single pump, a chunk that was read but not yet delivered stays in the pump and
// is handed to the next consumer instead of being lost.
type stdinPump struct {
	ch   chan []byte   // unbuffered: at most one chunk is held by the reader goroutine
	done chan struct{} // closed after the reader goroutine has delivered EOF or an error
	err  error         // read error (nil on EOF); valid after done is closed

	mu      sync.Mutex
	pending []byte // chunk taken from ch but only partially written by a previous consumer
}

// newStdinPump starts reading r (after applying -C and -i transforms) until EOF or error.
// It returns nil when stdin must not be read (-d or no stdin).
func newStdinPump(ctx context.Context, cfg Config, r io.Reader) *stdinPump {
	if cfg.DetachStdin || r == nil {
		return nil
	}
	if cfg.CRLF {
		r = newCRLFReader(r)
	}
	if cfg.Interval > 0 {
		r = newIntervalReader(ctx, r, cfg.Interval)
	}

	bufSize := copyBufSize
	if cfg.UDP {
		bufSize = udpBufSize
	}

	p := &stdinPump{
		ch:   make(chan []byte),
		done: make(chan struct{}),
	}
	go func() {
		defer close(p.done)
		for {
			buf := make([]byte, bufSize)
			n, err := r.Read(buf)
			if n > 0 {
				select {
				case p.ch <- buf[:n]:
				case <-ctx.Done():
					p.err = ctx.Err()
					return
				}
			}
			if err != nil {
				if !errors.Is(err, io.EOF) {
					p.err = err
				}
				return
			}
		}
	}()
	return p
}

// next returns the next chunk to send. ok is false when stdin is finished
// (err is the read error, nil on EOF) or when ctx is canceled (err is ctx.Err()).
func (p *stdinPump) next(ctx context.Context) (chunk []byte, ok bool, err error) {
	p.mu.Lock()
	if len(p.pending) > 0 {
		chunk = p.pending
		p.pending = nil
		p.mu.Unlock()
		return chunk, true, nil
	}
	p.mu.Unlock()

	select {
	case chunk = <-p.ch:
		return chunk, true, nil
	case <-ctx.Done():
		return nil, false, ctx.Err()
	case <-p.done:
		// The reader may have sent its last chunk just before closing done.
		select {
		case chunk = <-p.ch:
			return chunk, true, nil
		default:
		}
		return nil, false, p.err
	}
}

// unread keeps the unwritten tail of a chunk for the next consumer.
func (p *stdinPump) unread(rest []byte) {
	if len(rest) == 0 {
		return
	}
	p.mu.Lock()
	p.pending = append(rest[:len(rest):len(rest)], p.pending...)
	p.mu.Unlock()
}
