package main

import (
	"os"
	"syscall"
	"testing"
)

func TestSignalExitCode(t *testing.T) {
	if got := signalExitCode(os.Interrupt); got != 130 {
		t.Fatalf("SIGINT exit code = %d, want 130", got)
	}
	if got := signalExitCode(syscall.SIGTERM); got != 143 {
		t.Fatalf("SIGTERM exit code = %d, want 143", got)
	}
}
