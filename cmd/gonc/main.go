package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/jongho/go-nc/internal/nc"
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

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	os.Exit(nc.Run(ctx, cfg, os.Stdin, os.Stdout, os.Stderr))
}
