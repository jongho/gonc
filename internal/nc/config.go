package nc

import (
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/spf13/pflag"
)

// ErrHelp is returned when help output was requested.
var ErrHelp = pflag.ErrHelp

// Config holds parsed command-line options for a gonc invocation.
type Config struct {
	Checksum      bool
	Stats         bool
	Listen        bool
	Verbose       bool
	Hexdump       bool
	ShutdownOnEOF bool
	Timeout       time.Duration
	Addr          string
}

// ParseArgs parses CLI flags and positional arguments into a Config.
func ParseArgs(prog string, args []string, stderr io.Writer) (Config, error) {
	var cfg Config
	var timeoutSec uint

	fs := pflag.NewFlagSet(prog, pflag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVarP(&cfg.Checksum, "checksum", "c", false, "Compute SHA256 checksum on all network I/O")
	fs.BoolVarP(&cfg.Stats, "statistics", "s", false, "Show traffic statistics")
	fs.BoolVarP(&cfg.Listen, "listen", "l", false, "Work in listen mode")
	fs.BoolVarP(&cfg.Verbose, "verbose", "v", false, "Show verbose progress messages")
	fs.BoolVarP(&cfg.Hexdump, "hexdump", "x", false, "Show hexdump of traffic")
	fs.BoolVarP(&cfg.ShutdownOnEOF, "shutdown", "N", false, "Shutdown the network socket after EOF on stdin")
	fs.UintVarP(&timeoutSec, "timeout", "w", 0, "Connection timeout seconds")

	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: %s [options] server:port\nOptions: [default]\n", prog)
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}

	pos := fs.Args()
	if len(pos) < 1 {
		return Config{}, errors.New("missing address argument (expected server:port)")
	}

	cfg.Timeout = time.Duration(timeoutSec) * time.Second
	cfg.Addr = pos[0]
	return cfg, nil
}
