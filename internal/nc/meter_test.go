package nc

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHexdumpConcurrentNoInterleaving(t *testing.T) {
	var buf bytes.Buffer
	d := newSharedHexDumper(&buf)
	tx := d.NewStream('>')
	rx := d.NewStream('<')

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		chunk := bytes.Repeat([]byte("A"), 32)
		for i := 0; i < 50; i++ {
			tx.Write(chunk)
		}
	}()
	go func() {
		defer wg.Done()
		chunk := bytes.Repeat([]byte("B"), 32)
		for i := 0; i < 50; i++ {
			rx.Write(chunk)
		}
	}()
	wg.Wait()
	d.Close()

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 200 {
		t.Fatalf("expected 200 hex lines (100 tx + 100 rx), got %d", len(lines))
	}
	for i, line := range lines {
		switch {
		case strings.HasPrefix(line, "> "):
			if !strings.HasSuffix(line, "|AAAAAAAAAAAAAAAA|") {
				t.Fatalf("line %d corrupted tx output: %q", i, line)
			}
		case strings.HasPrefix(line, "< "):
			if !strings.HasSuffix(line, "|BBBBBBBBBBBBBBBB|") {
				t.Fatalf("line %d corrupted rx output: %q", i, line)
			}
		default:
			t.Fatalf("line %d missing direction prefix: %q", i, line)
		}
	}
}

func TestMeterActiveTransferSpeed(t *testing.T) {
	m := newMeter("to", "127.0.0.1:9000", true, nil)
	m.Record(bytes.Repeat([]byte("x"), 1024))
	time.Sleep(20 * time.Millisecond)
	m.Record(bytes.Repeat([]byte("y"), 1024))

	snap := m.Snapshot()
	if snap.Bytes != 2048 {
		t.Fatalf("Bytes = %d, want 2048", snap.Bytes)
	}
	if snap.Elapsed < 15*time.Millisecond {
		t.Fatalf("Elapsed = %v, expected >= 15ms", snap.Elapsed)
	}
	line := snap.FormatSummary(true, true)
	if !strings.Contains(line, "2.0 KB (") || !strings.Contains(line, "/s in ") {
		t.Fatalf("unexpected speed format: %q", line)
	}
	if strings.Contains(line, "NaN") || strings.Contains(line, "Inf") {
		t.Fatalf("speed contained NaN/Inf: %q", line)
	}
}
