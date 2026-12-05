package nc

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseArgsClientFormats(t *testing.T) {
	t.Run("nc host port (T6)", func(t *testing.T) {
		var stderr bytes.Buffer
		cfg, err := ParseArgs("gonc", []string{"127.0.0.1", "19006"}, &stderr)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cfg.Host != "127.0.0.1" || !reflect.DeepEqual(cfg.Ports, []int{19006}) {
			t.Fatalf("got host=%q ports=%v", cfg.Host, cfg.Ports)
		}
	})

	t.Run("compat host:port", func(t *testing.T) {
		var stderr bytes.Buffer
		cfg, err := ParseArgs("gonc", []string{"127.0.0.1:9000"}, &stderr)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cfg.Host != "127.0.0.1" || !reflect.DeepEqual(cfg.Ports, []int{9000}) {
			t.Fatalf("got host=%q ports=%v", cfg.Host, cfg.Ports)
		}
	})

	t.Run("compat ipv6 [::1]:9000", func(t *testing.T) {
		var stderr bytes.Buffer
		cfg, err := ParseArgs("gonc", []string{"-6", "[::1]:9000"}, &stderr)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !cfg.IPv6Only || cfg.Host != "::1" || !reflect.DeepEqual(cfg.Ports, []int{9000}) {
			t.Fatalf("got %+v", cfg)
		}
	})

	t.Run("port range with -z", func(t *testing.T) {
		var stderr bytes.Buffer
		cfg, err := ParseArgs("gonc", []string{"-z", "-v", "127.0.0.1", "20-23"}, &stderr)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !cfg.ZeroIO || cfg.Verbose != 1 || !reflect.DeepEqual(cfg.Ports, []int{20, 21, 22, 23}) {
			t.Fatalf("got %+v", cfg)
		}
	})
}

func TestParseArgsListenFormats(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantHost string
		wantPort int
	}{
		{"-l -p port (T7)", []string{"-l", "-p", "19007"}, "", 19007},
		{"-l port", []string{"-l", "9001"}, "", 9001},
		{"-l host port", []string{"-l", "127.0.0.1", "9002"}, "127.0.0.1", 9002},
		{"-l -s host -p port", []string{"-l", "-s", "127.0.0.1", "-p", "9003"}, "127.0.0.1", 9003},
		{"-l :port compat", []string{"-l", ":9004"}, "", 9004},
		{"-l host:port compat", []string{"-l", "127.0.0.1:9005"}, "127.0.0.1", 9005},
		{"-l host -p port", []string{"-l", "-p", "9006", "127.0.0.1"}, "127.0.0.1", 9006},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			cfg, err := ParseArgs("gonc", tc.args, &stderr)
			if err != nil {
				t.Fatalf("ParseArgs(%v) error: %v", tc.args, err)
			}
			if !cfg.Listen || cfg.Host != tc.wantHost || !reflect.DeepEqual(cfg.Ports, []int{tc.wantPort}) {
				t.Fatalf("got Listen=%v Host=%q Ports=%v, want Host=%q Port=%d",
					cfg.Listen, cfg.Host, cfg.Ports, tc.wantHost, tc.wantPort)
			}
		})
	}
}

func TestParseArgsFlagsAndLongOnlyExtensions(t *testing.T) {
	var stderr bytes.Buffer
	cfg, err := ParseArgs("gonc", []string{
		"-4", "-u", "-n", "-vv", "-N", "-d", "-C",
		"-w", "3", "-i", "2", "-q", "5",
		"-s", "127.0.0.1", "-p", "12345",
		"--checksum", "--stats", "--hexdump",
		"127.0.0.1", "9000",
	}, &stderr)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !cfg.IPv4Only || !cfg.UDP || !cfg.NumericOnly || cfg.Verbose != 2 || !cfg.ShutdownOnEOF || !cfg.DetachStdin || !cfg.CRLF {
		t.Fatalf("unexpected flags: %+v", cfg)
	}
	if cfg.Timeout != 3*time.Second || cfg.Interval != 2*time.Second {
		t.Fatalf("timeout=%v interval=%v", cfg.Timeout, cfg.Interval)
	}
	if !cfg.QuitAfterEOF || cfg.QuitWaitForever || cfg.QuitDelay != 5*time.Second {
		t.Fatalf("quit config unexpected: %+v", cfg)
	}
	if cfg.SourceAddr != "127.0.0.1" || cfg.SourcePort != "12345" {
		t.Fatalf("source=%s:%s", cfg.SourceAddr, cfg.SourcePort)
	}
	if !cfg.Checksum || !cfg.Stats || !cfg.Hexdump {
		t.Fatalf("long extensions not parsed: %+v", cfg)
	}

	// Old short flag -c must not be accepted as --checksum, and -x is now proxy address (not hexdump).
	if _, err := ParseArgs("gonc", []string{"-c", "127.0.0.1", "9000"}, &stderr); err == nil {
		t.Fatal("expected -c to be rejected")
	}
	cfgProxy, err := ParseArgs("gonc", []string{"-x", "127.0.0.1:1080", "127.0.0.1", "9000"}, &stderr)
	if err != nil {
		t.Fatalf("expected -x as proxy flag to succeed, got %v", err)
	}
	if cfgProxy.Hexdump || cfgProxy.ProxyAddr != "127.0.0.1:1080" || cfgProxy.ProxyProto != "5" {
		t.Fatalf("unexpected -x config: %+v", cfgProxy)
	}
}

func TestParseArgsQuitNegativeAndZero(t *testing.T) {
	var stderr bytes.Buffer

	cfg, err := ParseArgs("gonc", []string{"-q", "-1", "127.0.0.1", "9000"}, &stderr)
	if err != nil {
		t.Fatalf("-q -1 error: %v", err)
	}
	if !cfg.QuitAfterEOF || !cfg.QuitWaitForever {
		t.Fatalf("expected QuitWaitForever for -q -1, got %+v", cfg)
	}

	cfg2, err := ParseArgs("gonc", []string{"-Nq", "-2", "127.0.0.1", "9000"}, &stderr)
	if err != nil {
		t.Fatalf("-Nq -2 error: %v", err)
	}
	if !cfg2.ShutdownOnEOF || !cfg2.QuitAfterEOF || !cfg2.QuitWaitForever {
		t.Fatalf("expected -Nq -2 parsed properly, got %+v", cfg2)
	}

	cfg3, err := ParseArgs("gonc", []string{"-q", "0", "127.0.0.1", "9000"}, &stderr)
	if err != nil {
		t.Fatalf("-q 0 error: %v", err)
	}
	if !cfg3.QuitAfterEOF || cfg3.QuitWaitForever || cfg3.QuitDelay != 0 {
		t.Fatalf("expected immediate quit for -q 0, got %+v", cfg3)
	}
}

func TestParseArgsNumericOnlyAndConflicts(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"-n rejects hostname", []string{"-n", "localhost", "9000"}},
		{"-n rejects service name", []string{"-n", "127.0.0.1", "http"}},
		{"-n rejects -s hostname", []string{"-n", "-s", "localhost", "127.0.0.1", "9000"}},
		{"-4 and -6 conflict", []string{"-4", "-6", "127.0.0.1", "9000"}},
		{"-l and -z conflict", []string{"-l", "-z", "9000"}},
		{"-k without -l", []string{"-k", "127.0.0.1", "9000"}},
		{"-U with -4", []string{"-U", "-4", "/tmp/test.sock"}},
		{"-U with -p", []string{"-U", "-p", "9000", "/tmp/test.sock"}},
		{"-U missing path", []string{"-U"}},
		{"reversed port range", []string{"-z", "127.0.0.1", "30-20"}},
		{"negative -w", []string{"-w", "-1", "127.0.0.1", "9000"}},
		{"negative -i", []string{"-i", "-1", "127.0.0.1", "9000"}},
		{"missing args", []string{}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			if _, err := ParseArgs("gonc", tc.args, &stderr); err == nil {
				t.Fatalf("expected error for %v, got nil", tc.args)
			}
		})
	}
}

func TestParseArgsUnixAndHelp(t *testing.T) {
	var stderr bytes.Buffer
	cfg, err := ParseArgs("gonc", []string{"-l", "-U", "/tmp/gonc.sock"}, &stderr)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !cfg.Listen || !cfg.Unix || cfg.UnixPath != "/tmp/gonc.sock" {
		t.Fatalf("got %+v", cfg)
	}

	stderr.Reset()
	_, err = ParseArgs("gonc", []string{"-h"}, &stderr)
	if !errors.Is(err, ErrHelp) {
		t.Fatalf("err = %v, want ErrHelp", err)
	}
	if !strings.Contains(stderr.String(), "usage: gonc [-46CdhklNnrUuvz]") {
		t.Fatalf("expected usage in stderr, got %q", stderr.String())
	}
}

func TestParseArgsNoArgsPrintsUsage(t *testing.T) {
	var stderr bytes.Buffer
	_, err := ParseArgs("gonc", nil, &stderr)
	if !errors.Is(err, ErrUsage) {
		t.Fatalf("err = %v, want ErrUsage", err)
	}
	out := stderr.String()
	if !strings.Contains(out, "usage: gonc [-46CdhklNnrUuvz]") {
		t.Fatalf("expected nc-style usage synopsis in stderr, got %q", out)
	}
	if strings.Contains(out, "Options:") {
		t.Fatalf("no-arg usage should stay concise without full Options list, got %q", out)
	}
}

func TestParseArgsStage2Options(t *testing.T) {
	var stderr bytes.Buffer

	// Default proxy port 1080 for SOCKS5 and 3128 for HTTP CONNECT.
	cfg1, err := ParseArgs("gonc", []string{"-x", "127.0.0.1", "example.com", "80"}, &stderr)
	if err != nil {
		t.Fatalf("socks5 default port error: %v", err)
	}
	if cfg1.ProxyAddr != "127.0.0.1:1080" || cfg1.ProxyProto != "5" {
		t.Fatalf("got %+v", cfg1)
	}

	cfg2, err := ParseArgs("gonc", []string{"-x", "[::1]", "-X", "connect", "-P", "alice:pw", "example.com", "443"}, &stderr)
	if err != nil {
		t.Fatalf("http connect default port error: %v", err)
	}
	if cfg2.ProxyAddr != "[::1]:3128" || cfg2.ProxyProto != "connect" || cfg2.ProxyUser != "alice" || cfg2.ProxyPass != "pw" {
		t.Fatalf("got %+v", cfg2)
	}
	if !strings.Contains(stderr.String(), "warning: password given with -P") {
		t.Fatalf("expected -P password warning, stderr=%q", stderr.String())
	}

	cfg3, err := ParseArgs("gonc", []string{
		"-x", "127.0.0.1:9050", "-X", "4a", "-P", "bob",
		"-I", "65536", "-O", "32768", "-T", "af21", "-M", "64", "-r", "-z",
		"example.com", "80-82",
	}, &stderr)
	if err != nil {
		t.Fatalf("stage2 combined error: %v", err)
	}
	if cfg3.ProxyProto != "4A" || cfg3.RecvBuf != 65536 || cfg3.SendBuf != 32768 || !cfg3.HasTOS || cfg3.TOS != 0x48 || cfg3.TTL != 64 || !cfg3.Randomize {
		t.Fatalf("unexpected stage2 config: %+v", cfg3)
	}

	cfg4, err := ParseArgs("gonc", []string{"-u", "-W", "3", "-T", "0x10", "127.0.0.1", "9000"}, &stderr)
	if err != nil {
		t.Fatalf("udp -W -T hex error: %v", err)
	}
	if cfg4.RecvLimit != 3 || !cfg4.HasTOS || cfg4.TOS != 0x10 {
		t.Fatalf("got %+v", cfg4)
	}

	invalid := []struct {
		name string
		args []string
	}{
		{"-X without -x", []string{"-X", "5", "127.0.0.1", "9000"}},
		{"-P without -x", []string{"-P", "user", "127.0.0.1", "9000"}},
		{"-x with -l", []string{"-l", "-x", "127.0.0.1:1080", "9000"}},
		{"-x with -u", []string{"-u", "-x", "127.0.0.1:1080", "127.0.0.1", "9000"}},
		{"-x with -U", []string{"-U", "-x", "127.0.0.1:1080", "/tmp/a.sock"}},
		{"bad -X proto", []string{"-x", "127.0.0.1:1080", "-X", "http", "127.0.0.1", "9000"}},
		{"bad -T keyword", []string{"-T", "bogus", "127.0.0.1", "9000"}},
		{"-T out of range", []string{"-T", "0x100", "127.0.0.1", "9000"}},
		{"-M zero", []string{"-M", "0", "127.0.0.1", "9000"}},
		{"-M too large", []string{"-M", "256", "127.0.0.1", "9000"}},
		{"-W without -u", []string{"-W", "2", "127.0.0.1", "9000"}},
		{"negative -I", []string{"-I", "-1", "127.0.0.1", "9000"}},
		{"negative -O", []string{"-O", "-1", "127.0.0.1", "9000"}},
		{"negative -W", []string{"-u", "-W", "-1", "127.0.0.1", "9000"}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			stderr.Reset()
			if _, err := ParseArgs("gonc", tc.args, &stderr); err == nil {
				t.Fatalf("expected error for %v, got nil", tc.args)
			}
		})
	}
}

func TestParseArgsProxyPasswordFromEnv(t *testing.T) {
	orig := getenv
	defer func() { getenv = orig }()
	getenv = func(key string) string {
		if key == ProxyPasswordEnv {
			return "from-env"
		}
		return ""
	}

	var stderr bytes.Buffer
	cfg, err := ParseArgs("gonc", []string{"-x", "127.0.0.1:3128", "-X", "connect", "-P", "alice", "example.com", "443"}, &stderr)
	if err != nil {
		t.Fatalf("ParseArgs error: %v", err)
	}
	if cfg.ProxyUser != "alice" || cfg.ProxyPass != "from-env" {
		t.Fatalf("got user=%q pass=%q", cfg.ProxyUser, cfg.ProxyPass)
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr: %q", stderr.String())
	}
}
