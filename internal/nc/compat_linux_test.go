//go:build linux

package nc

import (
	"bytes"
	"context"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func requireOpenBSDNC(t *testing.T) string {
	t.Helper()
	ncPath, err := exec.LookPath("nc")
	if err != nil {
		t.Skip("system nc not found")
	}
	out, _ := exec.Command(ncPath, "-h").CombinedOutput()
	if !strings.Contains(string(out), "OpenBSD netcat") {
		t.Skip("system nc is not OpenBSD netcat")
	}
	return ncPath
}

func TestCompatWithSystemNC(t *testing.T) {
	ncPath := requireOpenBSDNC(t)

	t.Run("gonc client to system nc server", func(t *testing.T) {
		port := reserveTCPPort(t)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		var ncOut bytes.Buffer
		cmd := exec.CommandContext(ctx, ncPath, "-l", "-p", strconv.Itoa(port))
		cmd.Stdin = strings.NewReader("")
		cmd.Stdout = &ncOut
		if err := cmd.Start(); err != nil {
			t.Fatalf("start nc server: %v", err)
		}

		var cliOut, cliErr bytes.Buffer
		cliCode := 1
		for i := 0; i < 30; i++ {
			cliOut.Reset()
			cliErr.Reset()
			cfg := Config{
				Host:          "127.0.0.1",
				Ports:         []int{port},
				ShutdownOnEOF: true,
				Timeout:       time.Second,
			}
			cliCode = Run(ctx, cfg, strings.NewReader("hello-from-gonc\n"), &cliOut, &cliErr)
			if cliCode == 0 {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if cliCode != 0 {
			t.Fatalf("gonc client failed: code=%d stderr=%q", cliCode, cliErr.String())
		}
		if err := cmd.Wait(); err != nil {
			t.Fatalf("nc server failed: %v", err)
		}
		if ncOut.String() != "hello-from-gonc\n" {
			t.Fatalf("nc server stdout = %q, want %q", ncOut.String(), "hello-from-gonc\n")
		}
	})

	t.Run("system nc client to gonc server", func(t *testing.T) {
		port := reserveTCPPort(t)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		var srvOut, srvErr bytes.Buffer
		srvDone := make(chan int, 1)
		go func() {
			cfg := Config{
				Listen:      true,
				DetachStdin: true,
				Host:        "127.0.0.1",
				Ports:       []int{port},
				Stats:       true,
				Checksum:    true,
			}
			srvDone <- Run(ctx, cfg, nil, &srvOut, &srvErr)
		}()

		var err error
		for i := 0; i < 30; i++ {
			cmd := exec.CommandContext(ctx, ncPath, "-N", "-w", "1", "127.0.0.1", strconv.Itoa(port))
			cmd.Stdin = strings.NewReader("hello-from-nc\n")
			if err = cmd.Run(); err == nil {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if err != nil {
			t.Fatalf("nc client failed: %v", err)
		}

		select {
		case code := <-srvDone:
			if code != 0 {
				t.Fatalf("gonc server code = %d, stderr=%q", code, srvErr.String())
			}
		case <-time.After(2 * time.Second):
			t.Fatal("gonc server did not exit")
		}

		if srvOut.String() != "hello-from-nc\n" {
			t.Fatalf("gonc server stdout = %q, want %q", srvOut.String(), "hello-from-nc\n")
		}
		if !strings.Contains(srvErr.String(), "sha256(from ") {
			t.Fatalf("expected checksum on gonc server stderr, got %q", srvErr.String())
		}
	})
}
