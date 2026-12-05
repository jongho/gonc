# go-nc (`gonc`)

OpenBSD `nc` 호환 옵션과 동작을 제공하는 Go 기반 netcat 도구입니다.
기본 `nc` 기능에 더해 전송 데이터의 SHA-256 체크섬(`--checksum`), 전송 통계(`--stats`), 방향별 hexdump(`--hexdump`)를 `stderr`로 출력할 수 있습니다.

`gonc` is a Go implementation of netcat compatible with OpenBSD `nc`, with built-in SHA-256 checksumming (`--checksum`), traffic statistics (`--stats`), and directional hexdump (`--hexdump`) written to `stderr`.

---

## 설치 없이 바로 사용 / Prebuilt Binaries

GitHub Releases에서 OS·아키텍처에 맞는 단일 정적 바이너리(`CGO_ENABLED=0`, 외부 공유 라이브러리 의존성 없음)를 내려받아 별도 설치 없이 바로 실행할 수 있습니다.

Download a standalone static binary (zero runtime library dependencies) from [GitHub Releases](https://github.com/jongho/go-nc/releases) and run it directly:

```bash
# Linux (amd64) — Ubuntu, Debian, Alpine 등 배포판 무관
curl -fsSL https://github.com/jongho/go-nc/releases/latest/download/gonc-linux-amd64 -o gonc
chmod +x gonc
./gonc -h

# macOS (Apple Silicon)
curl -fsSL https://github.com/jongho/go-nc/releases/latest/download/gonc-darwin-arm64 -o gonc
chmod +x gonc
./gonc -h
```

제공 바이너리 (Release artifacts):
- `gonc-linux-amd64`, `gonc-linux-arm64`, `gonc-linux-armv7`
- `gonc-darwin-amd64`, `gonc-darwin-arm64`
- `gonc-windows-amd64.exe`, `gonc-windows-arm64.exe`
- `gonc-freebsd-amd64`
- `checksums.txt` (SHA-256 검증용)

## Go로 설치 및 빌드 / Install & Build from Source

Go 1.24 이상이 필요합니다 (Requires Go 1.24+).

```bash
go install github.com/jongho/go-nc/cmd/gonc@latest
```

소스에서 정적 바이너리 직접 빌드 (Build static binary from source):

```bash
git clone https://github.com/jongho/go-nc.git
cd go-nc
make build
./bin/gonc -h
```

---

## 사용법 / Usage

```text
gonc [options] [destination] [port]
gonc -l [options] [host] [port]
gonc [options] host:port
```

- `stdout`에는 네트워크에서 수신한 원본 데이터만 출력됩니다.
- `-v` 진행 메시지, `--stats`, `--checksum`, `--hexdump`, 오류 메시지는 모두 `stderr`로 출력됩니다.
- 기본 종료 규칙은 OpenBSD `nc`를 따릅니다. `stdin`이 EOF에 도달했을 때 소켓 쓰기 쪽을 닫으려면 `-N`을 사용하세요.

---

## 주요 옵션 / Options

### OpenBSD `nc` 호환 옵션

| 옵션 | 설명 | Description |
|---|---|---|
| `-4`, `-6` | IPv4 / IPv6만 사용 | Use IPv4 or IPv6 only |
| `-u` | UDP 모드 | Use UDP instead of TCP |
| `-U` | 유닉스 도메인 소켓 | Use UNIX-domain sockets |
| `-l` | 대기(서버) 모드 | Listen mode for inbound connections |
| `-k` | `-l`과 함께 연결 종료 후 다음 연결 계속 수락 | Keep listening for multiple sequential connections |
| `-p port` | 출발지 포트(연결 시) 또는 대기 포트(`-l` 시) | Local source port or listen port with `-l` |
| `-s addr` | 출발지 주소 또는 대기 바인드 주소 | Local source or listen bind address |
| `-n` | DNS·서비스명 풀이 비활성화(IP·숫자 포트만) | Numeric-only IP addresses and ports |
| `-v` | 자세한 출력(`-vv`로 더 자세히) | Verbose output (`-vv` for extra detail) |
| `-w secs` | 연결 및 유휴(네트워크·stdin 무활동) 시간 제한(초) | Connect and idle timeout in seconds |
| `-z` | 데이터 없이 연결 가능 여부만 검사(포트 범위 `lo-hi` 지원) | Zero-I/O port scanning (supports `lo-hi` ranges) |
| `-N` | `stdin` EOF 시 소켓 쓰기 쪽 닫기(`CloseWrite`) | Shutdown network write side after EOF on stdin |
| `-q secs` | `stdin` EOF 뒤 `secs`초 후 종료(음수면 계속 대기) | Quit `secs` after EOF on stdin (negative waits forever) |
| `-d` | `stdin`을 읽지 않음 | Detach from stdin |
| `-C` | 줄 끝 LF를 CRLF(`\r\n`)로 변환해 전송 | Send CRLF as line-ending |
| `-i secs` | 줄 전송 및 포트 검사 간격(초) | Delay interval for lines sent and ports scanned |
| `-x addr[:port]` | 프록시 주소 및 포트(기본: SOCKS `1080`, HTTP `3128`) | Proxy address and optional port |
| `-X proto` | 프록시 프로토콜(`4`, `4A`, `5`, `connect`, 기본 `5`) | Proxy protocol (`4`, `4A`, `5`, or `connect`) |
| `-P user[:pass]` | 프록시 인증 사용자명(또는 `user:pass`) | Proxy authentication username (or `user:pass`) |
| `-I len`, `-O len` | TCP 수신·송신 소켓 버퍼 크기(바이트) | TCP receive and send buffer length |
| `-T keyword` | IP TOS / DSCP 키워드 또는 숫자(`0x10`, `ef`, `af21` 등) | IP Type of Service / DSCP keyword or value |
| `-M ttl` | 송신 IPv4 TTL / IPv6 Hop Limit (`1`~`255`) | Outgoing IPv4 TTL / IPv6 Hop Limit |
| `-r` | `-z` 포트 검사 순서 무작위화 | Randomize remote port order |
| `-W n` | UDP 패킷 `n`개 수신 후 종료 | Terminate after receiving `n` UDP packets |
| `-h` | 도움말 출력 | Print usage help |

### `go-nc` 고유 옵션 (긴 옵션 전용)

| 옵션 | 설명 | Description |
|---|---|---|
| `--checksum` | 송신·수신 데이터의 SHA-256 체크섬을 `stderr`에 출력 | Print SHA-256 checksum of sent/received data to `stderr` |
| `--stats` | 방향별 전송 바이트·시간·속도를 `stderr`에 출력 | Print per-direction bytes, duration, and rate to `stderr` |
| `--hexdump` | 송신(`>`)·수신(`<`) 방향 표시를 붙인 hexdump를 `stderr`에 출력 | Print directional (`>`/`<`) hexdump to `stderr` |

---

## 예제 / Examples

### 파일 전송 + 체크섬 및 통계 확인

수신 서버:

```bash
gonc -l -p 9090 --checksum --stats > archive.tar.gz
```

송신 클라이언트 (`stdin` EOF 후 연결을 정상 종료하도록 `-N` 사용):

```bash
tar cf - . | gzip -9 | gonc -N -v --checksum --stats 192.0.2.10 9090
```

### 여러 연결 순차 수신 (`-l -k`)

```bash
gonc -lk 9090
```

### 포트 범위 검사 (`-z`)

```bash
gonc -zv -w 2 127.0.0.1 8000-8010
```

### UDP 통신 (`-u`)

```bash
# 서버
gonc -lu 9000

# 클라이언트
echo "ping" | gonc -u -w 2 127.0.0.1 9000
```

### 유닉스 도메인 소켓 (`-U`)

```bash
# 서버
gonc -lU /tmp/example.sock

# 클라이언트
echo "hello" | gonc -NU /tmp/example.sock
```

### CRLF 변환으로 HTTP 요청 전송 (`-C`)

```bash
printf "GET / HTTP/1.0\nHost: example.com\n\n" | gonc -C -N example.com 80
```

### 프록시 경유 연결 (`-x`, `-X`, `-P`)

```bash
# SOCKS5 프록시 (기본 프로토콜 5, 기본 포트 1080)
gonc -x 127.0.0.1:1080 example.com 80

# HTTP CONNECT 프록시 + 인증
gonc -x 127.0.0.1:3128 -X connect -P user:pass example.com 443
```

### 트래픽 hexdump 관찰 (`--hexdump`)

```bash
echo "hello" | gonc -N --hexdump 127.0.0.1 9000
```

---

## 출처 및 라이선스 / Origin & License

- 이 프로젝트는 [opencoff/go-nc](https://github.com/opencoff/go-nc)에서 출발해 개편되었습니다.
- 라이선스는 [LICENSE](LICENSE)(GPLv2)를 따릅니다.
