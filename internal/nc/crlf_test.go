package nc

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestCRLFReader(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain lf", "a\nb\n", "a\r\nb\r\n"},
		{"already crlf", "a\r\nb\r\n", "a\r\nb\r\n"},
		{"mixed", "a\nb\r\nc\n\nd", "a\r\nb\r\nc\r\n\r\nd"},
		{"no newline", "hello", "hello"},
		{"empty", "", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newCRLFReader(strings.NewReader(tc.in))
			got, err := io.ReadAll(r)
			if err != nil {
				t.Fatalf("ReadAll error: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("got %q, want %q", string(got), tc.want)
			}
		})
	}
}

func TestCRLFReaderSmallBufferBoundary(t *testing.T) {
	// Read 1 byte at a time to exercise prevCR state across chunk boundaries.
	r := newCRLFReader(strings.NewReader("foo\r\nbar\nbaz\r\n"))
	var out []byte
	buf := make([]byte, 1)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			out = append(out, buf[:n]...)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Read error: %v", err)
		}
	}
	want := "foo\r\nbar\r\nbaz\r\n"
	if string(out) != want {
		t.Fatalf("got %q, want %q", string(out), want)
	}
}

func TestIntervalReaderTimingAndCancel(t *testing.T) {
	start := time.Now()
	r := newIntervalReader(context.Background(), strings.NewReader("line1\nline2\nline3\n"), 40*time.Millisecond)
	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("ReadAll error: %v", err)
	}
	elapsed := time.Since(start)
	if string(got) != "line1\nline2\nline3\n" {
		t.Fatalf("got %q", string(got))
	}
	// 2 intervals between 3 lines => at least ~70ms.
	if elapsed < 65*time.Millisecond {
		t.Fatalf("elapsed = %v, expected >= 65ms", elapsed)
	}

	// Verify context cancellation interrupts sleep promptly.
	ctx, cancel := context.WithCancel(context.Background())
	r2 := newIntervalReader(ctx, strings.NewReader("a\nb\n"), 5*time.Second)
	buf := make([]byte, 64)
	n, err := r2.Read(buf)
	if err != nil || string(buf[:n]) != "a\n" {
		t.Fatalf("first read = (%q, %v)", string(buf[:n]), err)
	}
	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()
	startCancel := time.Now()
	_, err = r2.Read(buf)
	if err != context.Canceled {
		t.Fatalf("second read err = %v, want context.Canceled", err)
	}
	if time.Since(startCancel) > time.Second {
		t.Fatal("intervalReader did not cancel promptly")
	}
}
