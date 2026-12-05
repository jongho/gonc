package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/jongho/gonc/internal/nc"
)

func main() {
	prog := filepath.Base(os.Args[0])
	cfg, err := nc.ParseArgs(prog, os.Args[1:], os.Stderr)
	if err != nil {
		if errors.Is(err, nc.ErrHelp) {
			os.Exit(0)
		}
		if errors.Is(err, nc.ErrUsage) {
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "%s: %v\n", prog, err)
		os.Exit(1)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The first SIGINT/SIGTERM cancels the run so summaries are still printed;
	// handling is then reset so a second signal terminates immediately.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	var sigMu sync.Mutex
	var caught os.Signal
	go func() {
		select {
		case s := <-sigCh:
			sigMu.Lock()
			caught = s
			sigMu.Unlock()
			signal.Reset(os.Interrupt, syscall.SIGTERM)
			cancel()
		case <-ctx.Done():
		}
	}()

	code := nc.Run(ctx, cfg, os.Stdin, os.Stdout, os.Stderr)

	sigMu.Lock()
	s := caught
	sigMu.Unlock()
	if s != nil {
		code = signalExitCode(s)
	}
	os.Exit(code)
}

// signalExitCode returns the shell convention 128+n for a run ended by signal n
// (130 for SIGINT, 143 for SIGTERM), matching how OpenBSD nc is reported when killed.
func signalExitCode(s os.Signal) int {
	if n, ok := s.(syscall.Signal); ok {
		return 128 + int(n)
	}
	return 130
}
