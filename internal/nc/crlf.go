package nc

import (
	"bufio"
	"context"
	"errors"
	"io"
	"time"
)

// crlfReader translates bare LF ('\n') bytes into CRLF ("\r\n") without duplicating existing "\r\n".
type crlfReader struct {
	r       io.Reader
	pending []byte
	buf     []byte
	prevCR  bool
}

func newCRLFReader(r io.Reader) *crlfReader {
	return &crlfReader{
		r:   r,
		buf: make([]byte, 4096),
	}
}

func (c *crlfReader) Read(p []byte) (int, error) {
	if len(c.pending) > 0 {
		n := copy(p, c.pending)
		c.pending = c.pending[n:]
		return n, nil
	}

	readSize := len(c.buf)
	if len(p) < readSize {
		readSize = len(p)
		if readSize == 0 {
			return 0, nil
		}
	}

	n, err := c.r.Read(c.buf[:readSize])
	if n > 0 {
		out := make([]byte, 0, n+n/8)
		for _, b := range c.buf[:n] {
			if b == '\n' && !c.prevCR {
				out = append(out, '\r', '\n')
			} else {
				out = append(out, b)
			}
			c.prevCR = (b == '\r')
		}
		copied := copy(p, out)
		if copied < len(out) {
			c.pending = out[copied:]
		}
		if copied > 0 {
			// Deliver transformed bytes first; any non-nil err will be seen on subsequent reads or handled cleanly.
			if err == io.EOF && len(c.pending) > 0 {
				return copied, nil
			}
			return copied, err
		}
	}
	return 0, err
}

// maxIntervalLine caps how much -i buffers while looking for a newline, so input
// without newlines (binary data) is sent in bounded pieces instead of being held until EOF.
const maxIntervalLine = 64 * 1024

// intervalReader delivers input line-by-line (lines longer than maxIntervalLine are
// split), sleeping interval between consecutive lines. Like OpenBSD nc -i, but only
// for lines sent; received data is not delayed.
type intervalReader struct {
	ctx      context.Context
	br       *bufio.Reader
	interval time.Duration
	pending  []byte
	sentOne  bool
}

func newIntervalReader(ctx context.Context, r io.Reader, interval time.Duration) *intervalReader {
	return &intervalReader{
		ctx:      ctx,
		br:       bufio.NewReaderSize(r, maxIntervalLine),
		interval: interval,
	}
}

func (ir *intervalReader) Read(p []byte) (int, error) {
	if len(ir.pending) > 0 {
		n := copy(p, ir.pending)
		ir.pending = ir.pending[n:]
		return n, nil
	}

	slice, err := ir.br.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		err = nil // a full buffer without newline is sent as one piece
	}
	if len(slice) == 0 {
		return 0, err
	}
	line := append([]byte(nil), slice...)

	if ir.sentOne && ir.interval > 0 {
		timer := time.NewTimer(ir.interval)
		select {
		case <-timer.C:
		case <-ir.ctx.Done():
			timer.Stop()
			return 0, ir.ctx.Err()
		}
	}
	ir.sentOne = true

	n := copy(p, line)
	if n < len(line) {
		ir.pending = line[n:]
		if err == io.EOF {
			return n, nil
		}
	}
	return n, err
}

// sleepContext waits for d or returns early if ctx is canceled.
func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
