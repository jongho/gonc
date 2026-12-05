package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/jongho/go-nc/internal/nc"
)

func main() {
	prog := filepath.Base(os.Args[0])
	cfg, err := nc.ParseArgs(prog, os.Args[1:], os.Stderr)
	if err != nil {
		if errors.Is(err, nc.ErrHelp) {
			os.Exit(0)
		}
		fmt.Fprintf(os.Stderr, "%s: %v\n", prog, err)
		os.Exit(1)
	}
	os.Exit(nc.Run(context.Background(), cfg, os.Stdin, os.Stdout, os.Stderr))
}
