package nc

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/pflag"
)

// ErrHelp is returned when help output was requested.
var ErrHelp = pflag.ErrHelp

// ErrUsage is returned when usage synopsis was printed due to missing arguments.
var ErrUsage = errors.New("usage")

func printUsageSynopsis(w io.Writer, prog string) {
	pad := strings.Repeat(" ", len("usage: "))
	indent := pad + strings.Repeat(" ", len(prog)+1)
	fmt.Fprintf(w, "usage: %s [-46CdhklNnUuvz] [-i interval] [-p source_port]\n", prog)
	fmt.Fprintf(w, "%s[-q seconds] [-s sourceaddr] [-w timeout]\n", indent)
	fmt.Fprintf(w, "%s[--checksum] [--stats] [--hexdump]\n", indent)
	fmt.Fprintf(w, "%s[destination] [port]\n", indent)
	fmt.Fprintf(w, "%s%s -l [options] [host] [port]\n", pad, prog)
	fmt.Fprintf(w, "%s%s [options] host:port\n", pad, prog)
}

// Config holds parsed command-line options and targets for a gonc invocation.
type Config struct {
	// Protocol and addressing
	IPv4Only    bool
	IPv6Only    bool
	UDP         bool
	Unix        bool
	NumericOnly bool

	// Listen / bind / source
	Listen     bool
	KeepOpen   bool
	SourceAddr string
	SourcePort string

	// Targets
	Host     string
	Ports    []int
	UnixPath string

	// Transfer and termination controls
	Timeout         time.Duration
	ZeroIO          bool
	ShutdownOnEOF   bool
	QuitAfterEOF    bool
	QuitDelay       time.Duration
	QuitWaitForever bool
	DetachStdin     bool
	CRLF            bool
	Interval        time.Duration

	// Output and go-nc extensions (long options only)
	Verbose  int
	Checksum bool
	Stats    bool
	Hexdump  bool
}

// ParseArgs parses OpenBSD nc-compatible flags, go-nc long flags, and positional arguments.
func ParseArgs(prog string, args []string, stderr io.Writer) (Config, error) {
	var cfg Config
	var timeoutSec int
	var intervalSec int
	var quitSec int

	fs := pflag.NewFlagSet(prog, pflag.ContinueOnError)
	fs.SetOutput(stderr)

	// OpenBSD nc 1st-stage flags
	fs.BoolVarP(&cfg.IPv4Only, "ipv4", "4", false, "Use IPv4 only")
	fs.BoolVarP(&cfg.IPv6Only, "ipv6", "6", false, "Use IPv6 only")
	fs.BoolVarP(&cfg.UDP, "udp", "u", false, "Use UDP instead of TCP")
	fs.BoolVarP(&cfg.Unix, "unixsock", "U", false, "Use UNIX-domain sockets")
	fs.BoolVarP(&cfg.Listen, "listen", "l", false, "Listen mode, for inbound connects")
	fs.BoolVarP(&cfg.KeepOpen, "keep-open", "k", false, "Keep inbound sockets open for multiple connects (requires -l)")
	fs.StringVarP(&cfg.SourcePort, "source-port", "p", "", "Specify source port (or listen port with -l)")
	fs.StringVarP(&cfg.SourceAddr, "source", "s", "", "Specify local source or listen address")
	fs.BoolVarP(&cfg.NumericOnly, "numeric", "n", false, "Do not perform DNS or service lookups")
	fs.CountVarP(&cfg.Verbose, "verbose", "v", "Verbose output (repeat for more detail, e.g. -vv)")
	fs.IntVarP(&timeoutSec, "wait", "w", 0, "Timeout for connects and idle connections in seconds")
	fs.BoolVarP(&cfg.ZeroIO, "zero", "z", false, "Zero-I/O mode (port scanning)")
	fs.BoolVarP(&cfg.ShutdownOnEOF, "shutdown", "N", false, "Shutdown the network socket after EOF on stdin")
	fs.IntVarP(&quitSec, "quit", "q", 0, "Quit after EOF on stdin and delay of secs (negative waits forever)")
	fs.BoolVarP(&cfg.DetachStdin, "detach", "d", false, "Do not read from stdin")
	fs.BoolVarP(&cfg.CRLF, "crlf", "C", false, "Send CRLF as line-ending")
	fs.IntVarP(&intervalSec, "interval", "i", 0, "Delay interval for lines sent and ports scanned in seconds")

	// go-nc unique extensions (long options only)
	fs.BoolVar(&cfg.Checksum, "checksum", false, "Print SHA-256 checksum of traffic to stderr")
	fs.BoolVar(&cfg.Stats, "stats", false, "Print traffic statistics to stderr")
	fs.BoolVar(&cfg.Hexdump, "hexdump", false, "Print directional hexdump of traffic to stderr")

	fs.Usage = func() {
		printUsageSynopsis(stderr, prog)
		fmt.Fprintf(stderr, "\nOptions:\n")
		fs.PrintDefaults()
	}

	if len(args) == 0 {
		printUsageSynopsis(stderr, prog)
		return Config{}, ErrUsage
	}

	// Normalize "-q -1" style negative value after -q/--quit so pflag does not misread "-1" as a shorthand flag.
	normArgs := normalizeNegativeQuit(args)

	if err := fs.Parse(normArgs); err != nil {
		return Config{}, err
	}

	if timeoutSec < 0 {
		return Config{}, errors.New("-w timeout must be non-negative")
	}
	if intervalSec < 0 {
		return Config{}, errors.New("-i interval must be non-negative")
	}
	cfg.Timeout = time.Duration(timeoutSec) * time.Second
	cfg.Interval = time.Duration(intervalSec) * time.Second

	if fs.Changed("quit") {
		cfg.QuitAfterEOF = true
		if quitSec < 0 {
			cfg.QuitWaitForever = true
		} else {
			cfg.QuitDelay = time.Duration(quitSec) * time.Second
		}
	}

	// Validate mutually exclusive / dependent options.
	if cfg.IPv4Only && cfg.IPv6Only {
		return Config{}, errors.New("cannot specify both -4 and -6")
	}
	if cfg.Listen && cfg.ZeroIO {
		return Config{}, errors.New("cannot use -z and -l together")
	}
	if cfg.KeepOpen && !cfg.Listen {
		return Config{}, errors.New("must use -l with -k")
	}
	if cfg.Unix {
		if cfg.IPv4Only || cfg.IPv6Only {
			return Config{}, errors.New("cannot use -4 or -6 with -U")
		}
		if cfg.SourcePort != "" {
			return Config{}, errors.New("cannot use -p with -U")
		}
	}

	pos := fs.Args()

	if cfg.Unix {
		if len(pos) != 1 {
			return Config{}, errors.New("UNIX-domain socket mode (-U) requires exactly one socket path")
		}
		cfg.UnixPath = pos[0]
		return cfg, nil
	}

	proto := cfg.portLookupProto()

	if cfg.NumericOnly && cfg.SourceAddr != "" {
		if err := validateNumericAddr(cfg.SourceAddr); err != nil {
			return Config{}, fmt.Errorf("invalid -s address with -n: %w", err)
		}
	}

	if cfg.Listen {
		if err := parseListenArgs(&cfg, pos, proto); err != nil {
			return Config{}, err
		}
		return cfg, nil
	}

	if err := parseClientArgs(&cfg, pos, proto); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// normalizeNegativeQuit converts ["-q", "-1"] (or ["-Nq", "-1"], ["--quit", "-1"]) into "-q=-1"
// before pflag parsing, stopping at "--".
func normalizeNegativeQuit(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			out = append(out, args[i:]...)
			break
		}
		isQuitFlag := a == "--quit" || (len(a) >= 2 && a[0] == '-' && a[1] != '-' && !strings.Contains(a, "=") && a[len(a)-1] == 'q')
		if isQuitFlag && i+1 < len(args) && isNegativeInt(args[i+1]) {
			out = append(out, a+"="+args[i+1])
			i++
			continue
		}
		out = append(out, a)
	}
	return out
}

func isNegativeInt(s string) bool {
	if len(s) < 2 || s[0] != '-' {
		return false
	}
	_, err := strconv.Atoi(s)
	return err == nil
}

func parseListenArgs(cfg *Config, pos []string, proto string) error {
	var host, portStr string
	host = cfg.SourceAddr

	switch len(pos) {
	case 0:
		if cfg.SourcePort == "" {
			return errors.New("missing port for listen mode (-l)")
		}
		portStr = cfg.SourcePort
	case 1:
		if cfg.SourcePort != "" {
			// e.g. gonc -l -p 9000 127.0.0.1
			if cfg.SourceAddr != "" {
				return errors.New("cannot specify both -s and a positional host")
			}
			host = pos[0]
			portStr = cfg.SourcePort
		} else if h, p, ok := splitHostPortCompat(pos[0]); ok {
			// Backward compatibility: gonc -l :9000 or gonc -l 127.0.0.1:9000
			if h != "" {
				if cfg.SourceAddr != "" {
					return errors.New("cannot specify both -s and host in host:port")
				}
				host = h
			}
			portStr = p
		} else {
			// Standard nc: gonc -l 9000
			portStr = pos[0]
		}
	case 2:
		if cfg.SourcePort != "" {
			return errors.New("cannot specify both -p and positional port with -l")
		}
		if cfg.SourceAddr != "" {
			return errors.New("cannot specify both -s and positional host with -l")
		}
		host = pos[0]
		portStr = pos[1]
	default:
		return errors.New("too many arguments for listen mode (-l)")
	}

	if cfg.NumericOnly && host != "" {
		if err := validateNumericAddr(host); err != nil {
			return fmt.Errorf("invalid host with -n: %w", err)
		}
	}

	port, err := parseSinglePort(portStr, proto, cfg.NumericOnly, true)
	if err != nil {
		return err
	}

	cfg.Host = host
	cfg.Ports = []int{port}
	// In listen mode -p/-s specify the listening endpoint, not a dial source.
	cfg.SourceAddr = ""
	cfg.SourcePort = ""
	return nil
}

func parseClientArgs(cfg *Config, pos []string, proto string) error {
	if len(pos) == 0 {
		return errors.New("missing destination host and port")
	}

	var host string
	var portSpecs []string

	if len(pos) == 1 {
		h, p, ok := splitHostPortCompat(pos[0])
		if !ok || h == "" || p == "" {
			return fmt.Errorf("missing port in address %q (use 'host port' or 'host:port')", pos[0])
		}
		host = h
		portSpecs = []string{p}
	} else {
		host = pos[0]
		portSpecs = pos[1:]
	}

	if cfg.NumericOnly {
		if err := validateNumericAddr(host); err != nil {
			return fmt.Errorf("invalid destination with -n: %w", err)
		}
	}

	if cfg.SourcePort != "" {
		p, err := parseSinglePort(cfg.SourcePort, proto, cfg.NumericOnly, false)
		if err != nil {
			return fmt.Errorf("invalid -p source port: %w", err)
		}
		cfg.SourcePort = strconv.Itoa(p)
	}

	var ports []int
	for _, spec := range portSpecs {
		ps, err := parsePortSpec(spec, proto, cfg.NumericOnly)
		if err != nil {
			return err
		}
		ports = append(ports, ps...)
	}

	cfg.Host = host
	cfg.Ports = ports
	return nil
}

func splitHostPortCompat(s string) (string, string, bool) {
	if !strings.Contains(s, ":") {
		return "", "", false
	}
	h, p, err := net.SplitHostPort(s)
	if err != nil {
		return "", "", false
	}
	return h, p, true
}

func validateNumericAddr(addr string) error {
	if _, err := netip.ParseAddr(addr); err != nil {
		return fmt.Errorf("%q is not a numeric IP address", addr)
	}
	return nil
}

func parsePortSpec(spec, proto string, numericOnly bool) ([]int, error) {
	if loStr, hiStr, ok := strings.Cut(spec, "-"); ok && loStr != "" && hiStr != "" {
		lo, err := parseSinglePort(loStr, proto, numericOnly, false)
		if err != nil {
			return nil, fmt.Errorf("invalid port range %q: %w", spec, err)
		}
		hi, err := parseSinglePort(hiStr, proto, numericOnly, false)
		if err != nil {
			return nil, fmt.Errorf("invalid port range %q: %w", spec, err)
		}
		if lo > hi {
			return nil, fmt.Errorf("invalid port range %q: start %d > end %d", spec, lo, hi)
		}
		ports := make([]int, 0, hi-lo+1)
		for p := lo; p <= hi; p++ {
			ports = append(ports, p)
		}
		return ports, nil
	}

	p, err := parseSinglePort(spec, proto, numericOnly, false)
	if err != nil {
		return nil, err
	}
	return []int{p}, nil
}

func parseSinglePort(s, proto string, numericOnly, allowZero bool) (int, error) {
	if n, err := strconv.Atoi(s); err == nil {
		minPort := 1
		if allowZero {
			minPort = 0
		}
		if n < minPort || n > 65535 {
			return 0, fmt.Errorf("port %d out of range (%d-65535)", n, minPort)
		}
		return n, nil
	}
	if numericOnly {
		return 0, fmt.Errorf("invalid numeric port %q", s)
	}
	p, err := net.LookupPort(proto, s)
	if err != nil {
		return 0, fmt.Errorf("unknown service/port %q: %w", s, err)
	}
	return p, nil
}

func (cfg Config) networkName() string {
	if cfg.Unix {
		if cfg.UDP {
			return "unixgram"
		}
		return "unix"
	}
	if cfg.UDP {
		if cfg.IPv4Only {
			return "udp4"
		}
		if cfg.IPv6Only {
			return "udp6"
		}
		return "udp"
	}
	if cfg.IPv4Only {
		return "tcp4"
	}
	if cfg.IPv6Only {
		return "tcp6"
	}
	return "tcp"
}

func (cfg Config) portLookupProto() string {
	if cfg.UDP {
		return "udp"
	}
	return "tcp"
}
