package nc

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"strings"
	"sync"
	"time"
)

var sizeUnits = []string{"B", "KB", "MB", "GB", "TB", "PB", "EB"}

// human converts a byte count into a human-readable value and binary unit.
func human(n uint64) (float64, string) {
	return humanFloat(float64(n))
}

func humanFloat(v float64) (float64, string) {
	idx := 0
	for v >= 1024 && idx < len(sizeUnits)-1 {
		v /= 1024
		idx++
	}
	return v, sizeUnits[idx]
}

// syncWriter serializes concurrent writes to an underlying io.Writer.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func newSyncWriter(w io.Writer) *syncWriter {
	return &syncWriter{w: w}
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// hexStream writes synchronized, direction-prefixed hexdump lines for one direction.
type hexStream struct {
	shared *sharedHexDumper
	prefix byte
	offset uint64
	line   [16]byte
	used   int
}

// sharedHexDumper coordinates synchronized hexdump output across directions.
type sharedHexDumper struct {
	mu      sync.Mutex
	w       io.Writer
	closed  bool
	streams []*hexStream
}

func newSharedHexDumper(w io.Writer) *sharedHexDumper {
	return &sharedHexDumper{w: w}
}

func (d *sharedHexDumper) NewStream(prefix byte) *hexStream {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := &hexStream{shared: d, prefix: prefix}
	d.streams = append(d.streams, s)
	return s
}

func (s *hexStream) Write(p []byte) {
	d := s.shared
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || len(p) == 0 {
		return
	}
	for len(p) > 0 {
		n := copy(s.line[s.used:], p)
		s.used += n
		p = p[n:]
		if s.used == len(s.line) {
			s.flushLocked()
		}
	}
}

func (s *hexStream) flushLocked() {
	if s.used == 0 {
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%c %08x  ", s.prefix, s.offset)
	for i := 0; i < 16; i++ {
		if i < s.used {
			fmt.Fprintf(&b, "%02x ", s.line[i])
		} else {
			b.WriteString("   ")
		}
		if i == 7 {
			b.WriteByte(' ')
		}
	}
	b.WriteString(" |")
	for i := 0; i < s.used; i++ {
		c := s.line[i]
		if c >= 0x20 && c <= 0x7e {
			b.WriteByte(c)
		} else {
			b.WriteByte('.')
		}
	}
	b.WriteString("|\n")
	_, _ = io.WriteString(s.shared.w, b.String())
	s.offset += uint64(s.used)
	s.used = 0
}

// Close flushes all pending partial lines and prevents further writes.
func (d *sharedHexDumper) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	for _, s := range d.streams {
		s.flushLocked()
	}
	d.closed = true
}

// Meter tracks byte count, active transfer duration, SHA-256 checksum, and optional hexdump.
type Meter struct {
	mu      sync.Mutex
	dir     string
	peer    string
	bytes   uint64
	firstAt time.Time
	lastAt  time.Time
	hash    hash.Hash
	hex     *hexStream
}

// MeterSnapshot is a thread-safe snapshot of Meter state.
type MeterSnapshot struct {
	Dir     string
	Peer    string
	Bytes   uint64
	Elapsed time.Duration
	SHA256  string
}

func newMeter(dir, peer string, enableHash bool, hexOut *hexStream) *Meter {
	m := &Meter{
		dir:  dir,
		peer: peer,
		hex:  hexOut,
	}
	if enableHash {
		m.hash = sha256.New()
	}
	return m
}

// Record records transferred bytes p with the current timestamp.
func (m *Meter) Record(p []byte) {
	if len(p) == 0 {
		return
	}
	now := time.Now()
	m.mu.Lock()
	if m.firstAt.IsZero() {
		m.firstAt = now
	}
	m.lastAt = now
	m.bytes += uint64(len(p))
	if m.hash != nil {
		m.hash.Write(p)
	}
	hexOut := m.hex
	m.mu.Unlock()

	if hexOut != nil {
		hexOut.Write(p)
	}
}

// Snapshot returns a consistent snapshot of the meter's counters and checksum.
func (m *Meter) Snapshot() MeterSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()

	var elapsed time.Duration
	if !m.firstAt.IsZero() && m.lastAt.After(m.firstAt) {
		elapsed = m.lastAt.Sub(m.firstAt)
	}
	var sum string
	if m.hash != nil {
		sum = hex.EncodeToString(m.hash.Sum(nil))
	}
	return MeterSnapshot{
		Dir:     m.dir,
		Peer:    m.peer,
		Bytes:   m.bytes,
		Elapsed: elapsed,
		SHA256:  sum,
	}
}

// FormatSummary formats statistics and/or checksum for stderr reporting.
// Returns an empty string when neither stats nor checksum is enabled.
func (s MeterSnapshot) FormatSummary(showStats, showChecksum bool) string {
	var parts []string
	if showStats {
		sz, units := human(s.Bytes)
		if s.Bytes > 0 && s.Elapsed > 0 {
			rateVal, rateUnit := humanFloat(float64(s.Bytes) / s.Elapsed.Seconds())
			parts = append(parts, fmt.Sprintf("%.1f %s (%.1f %s/s in %.2fs) %s %s",
				sz, units, rateVal, rateUnit, s.Elapsed.Seconds(), s.Dir, s.Peer))
		} else {
			parts = append(parts, fmt.Sprintf("%.1f %s %s %s", sz, units, s.Dir, s.Peer))
		}
	}
	if showChecksum {
		parts = append(parts, fmt.Sprintf("sha256(%s %s)=%s", s.Dir, s.Peer, s.SHA256))
	}
	return strings.Join(parts, " ")
}

// meteredWriter wraps an io.Writer and records every byte actually written.
type meteredWriter struct {
	dst   io.Writer
	meter *Meter
}

func (w *meteredWriter) Write(p []byte) (int, error) {
	n, err := w.dst.Write(p)
	if n > 0 && w.meter != nil {
		w.meter.Record(p[:n])
	}
	return n, err
}
