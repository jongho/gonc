# gonc

OpenBSD `nc` 호환 옵션과 동작을 제공하는 Go 기반 netcat 도구입니다.
기본 `nc` 기능에 더해 전송 데이터의 SHA-256 체크섬(`--checksum`), 전송 통계(`--stats`), 방향별 hexdump(`--hexdump`)를 `stderr`로 출력할 수 있습니다.

`gonc` is a Go implementation of netcat compatible with OpenBSD `nc`, with built-in SHA-256 checksumming (`--checksum`), traffic statistics (`--stats`), and directional hexdump (`--hexdump`) written to `stderr`.

---

## 설치 없이 바로 사용 / Prebuilt Binaries

GitHub Releases에서 OS·아키텍처에 맞는 단일 바이너리(`CGO_ENABLED=0`)를 내려받아 별도 설치 없이 바로 실행할 수 있습니다. Linux·FreeBSD 바이너리는 완전한 정적 바이너리이고, macOS·Windows 바이너리는 OS 기본 시스템 라이브러리만 사용합니다.

Download a standalone binary from [GitHub Releases](https://github.com/jongho/gonc/releases) and run it directly. Linux and FreeBSD builds are fully static; macOS and Windows builds use only the OS system libraries:

```bash
# Linux (amd64) — Ubuntu, Debian, Alpine 등 배포판 무관
curl -fsSL https://github.com/jongho/gonc/releases/latest/download/gonc-linux-amd64 -o gonc
chmod +x gonc
./gonc -h
```

```bash
# macOS (Apple Silicon)
curl -fsSL https://github.com/jongho/gonc/releases/latest/download/gonc-darwin-arm64 -o gonc
chmod +x gonc
./gonc -h
```

제공 바이너리 (Release artifacts):
- `gonc-linux-amd64`, `gonc-linux-arm64`, `gonc-linux-armv7`
- `gonc-darwin-amd64`, `gonc-darwin-arm64`
- `gonc-windows-amd64.exe`, `gonc-windows-arm64.exe`
- `gonc-freebsd-amd64`
- `checksums.txt` (SHA-256 검증용)

내려받은 파일 검증 (Verify downloads):

```bash
curl -fsSLO https://github.com/jongho/gonc/releases/latest/download/checksums.txt
curl -fsSLO https://github.com/jongho/gonc/releases/latest/download/gonc-linux-amd64
sha256sum -c --ignore-missing checksums.txt
```

## Go로 설치 및 빌드 / Install & Build from Source

Go 1.24 이상이 필요합니다 (Requires Go 1.24+).

```bash
go install github.com/jongho/gonc@latest
```

소스에서 정적 바이너리 직접 빌드 (Build static binary from source):

```bash
git clone https://github.com/jongho/gonc.git
cd gonc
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
- 연결이 거부되거나 시간이 지나 실패한 포트는 `-v`를 줄 때만 메시지를 출력합니다(OpenBSD `nc`와 같음). 이름 풀이 실패와 프록시 오류는 항상 출력합니다.

### 종료 코드 / Exit status

| 코드 | 의미 | Meaning |
|---|---|---|
| `0` | 성공. 포트를 여러 개 주면 하나라도 연결되면 성공, `-z`는 하나라도 열려 있으면 성공 | Success; with several ports, at least one connected (`-z`: at least one open) |
| `1` | 연결 실패, 전송 중 오류, 잘못된 옵션 | Connection failure, relay error, or invalid options |
| `130`, `143` | `SIGINT`(Ctrl-C), `SIGTERM`으로 중단됨. 통계·체크섬은 출력한 뒤 종료 | Interrupted by `SIGINT` or `SIGTERM` (summaries are still printed) |

---

## 주요 옵션 / Options

### OpenBSD `nc` 호환 옵션

| 옵션 | 설명 | Description |
|---|---|---|
| `-4`, `-6` | IPv4 / IPv6만 사용 | Use IPv4 or IPv6 only |
| `-u` | UDP 모드 | Use UDP instead of TCP |
| `-U` | 유닉스 도메인 소켓(`-u`와 함께 쓰면 datagram 소켓) | Use UNIX-domain sockets (datagram with `-u`) |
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
| `-i secs` | 보내는 줄 사이와 포트 검사 사이 간격(초). 받는 쪽은 늦추지 않음 | Delay between lines sent and ports scanned (received data is not delayed) |
| `-x addr[:port]` | 프록시 주소 및 포트(기본: SOCKS `1080`, HTTP `3128`) | Proxy address and optional port |
| `-X proto` | 프록시 프로토콜(`4`, `4A`, `5`, `connect`, 기본 `5`) | Proxy protocol (`4`, `4A`, `5`, or `connect`) |
| `-P user` | 프록시 인증 사용자명(비밀번호는 환경 변수 `GONC_PROXY_PASSWORD`로 지정) | Proxy authentication username (password from `GONC_PROXY_PASSWORD`) |
| `-I len`, `-O len` | TCP 수신·송신 소켓 버퍼 크기(바이트) | TCP receive and send buffer length |
| `-T keyword` | IP TOS / DSCP 키워드 또는 숫자(`0x10`, `ef`, `af21` 등) | IP Type of Service / DSCP keyword or value |
| `-M ttl` | 송신 IPv4 TTL / IPv6 Hop Limit (`1`～`255`) | Outgoing IPv4 TTL / IPv6 Hop Limit |
| `-r` | 여러 포트에 연결하거나 검사(`-z`)할 때 포트 순서 무작위화 | Randomize remote port order (connects and `-z` scans) |
| `-W n` | UDP 패킷 `n`개 수신 후 종료(`-u` 필요) | Terminate after receiving `n` UDP packets (requires `-u`) |
| `-h` | 도움말 출력 | Print usage help |

### `gonc` 고유 옵션 (긴 옵션 전용)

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

`stdin` 입력은 연결 사이에 이어서 전달됩니다. 연결이 없는 동안 들어온 입력은 버리지 않고 다음 연결로 보냅니다.

Input on `stdin` is shared across connections; input that arrives between connections is sent to the next one.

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

# HTTP CONNECT 프록시 + 인증 (비밀번호는 환경 변수로)
GONC_PROXY_PASSWORD='secret' gonc -x 127.0.0.1:3128 -X connect -P user example.com 443
```

비밀번호를 `-P user:pass`처럼 명령줄에 쓰면 같은 장비의 다른 사용자가 `ps`로 볼 수 있고 셸 기록에도 남습니다. 호환을 위해 아직 받지만 경고를 출력합니다. 비밀번호는 `GONC_PROXY_PASSWORD`로 지정하세요.

Passwords given as `-P user:pass` are visible to other users via `ps` and stay in shell history. They are still accepted for compatibility but print a warning; use `GONC_PROXY_PASSWORD` instead.

### 트래픽 hexdump 관찰 (`--hexdump`)

```bash
echo "hello" | gonc -N --hexdump 127.0.0.1 9000
```

---

## 고급 활용법 / Advanced Usage

`iperf`, `curl`, 전용 디버거 등이 없는 최소 환경·컨테이너에서도 `gonc` 하나로 여러 네트워크 작업을 처리할 수 있습니다.

### 1. `iperf` 없이 간이 네트워크 속도 측정 (`--stats`, `-I`, `-O`)

수신 측에서 데이터를 `/dev/null`로 흘려보내고, 송신 측에서 `/dev/zero`를 일정량 보내 TCP 처리량을 측정합니다.

```bash
# 수신 서버
gonc -l -p 9000 --stats > /dev/null
```

```bash
# 송신 클라이언트 (100 MiB 전송 후 종료)
dd if=/dev/zero bs=1M count=100 2>/dev/null | gonc -N --stats 192.0.2.10 9000

# 소켓 버퍼 크기를 늘려 비교 측정
dd if=/dev/zero bs=1M count=100 2>/dev/null | gonc -N -O 262144 --stats 192.0.2.10 9000
```

### 2. 임시 파일 없는 디렉터리 실시간 전송 + 무결성 검증 (`--checksum`)

체크섬과 통계는 `stderr`로만 출력되므로 `stdout`의 압축 스트림을 깨지 않고 바로 `tar`로 풀면서 양쪽 SHA-256 일치 여부를 확인할 수 있습니다.

```bash
# 수신 서버 (수신 즉시 압축 해제)
gonc -l -p 9090 --checksum --stats | tar xzf - -C /dst/dir
```

```bash
# 송신 클라이언트
tar czf - -C /src/dir . | gonc -N --checksum --stats 192.0.2.10 9090
```

### 3. SSH `ProxyCommand`로 SOCKS5 / HTTP 프록시 경유 접속 (`-x`, `-X`)

방화벽 내부의 SOCKS5 또는 HTTP CONNECT 프록시를 통해 외부·내부 SSH 서버에 바로 접속할 수 있습니다.

```bash
# SOCKS5 프록시 경유
ssh -o ProxyCommand="gonc -x 127.0.0.1:1080 -X 5 %h %p" user@target.example.com

# HTTP CONNECT 프록시 경유 (인증 포함, 비밀번호는 ssh를 실행하는 셸의 환경 변수로)
export GONC_PROXY_PASSWORD='secret'
ssh -o ProxyCommand="gonc -x proxy.corp.local:3128 -X connect -P user %h %p" user@target.example.com
```

### 4. 프로토콜 원문 디버깅 및 요청 패킷 덤프 (`-C`, `-d`, `--hexdump`)

전용 클라이언트 없이 Redis·SMTP·HTTP 같은 텍스트/바이너리 프로토콜을 직접 테스트하거나, 클라이언트가 보내는 원본 요청 바이트를 방향(`>`/`<`)과 함께 확인할 수 있습니다.

```bash
# Redis 서버에 직접 명령 전송 및 왕복 패킷 hexdump 확인
printf "PING\nINFO server\nQUIT\n" | gonc -C -N --hexdump 127.0.0.1 6379

# 로컬 8080 포트로 들어오는 클라이언트 요청 원문만 hex로 관찰
gonc -l -p 8080 -d --hexdump > /dev/null
```

### 5. 배포 스크립트 포트 대기 및 1회용 간이 HTTP 응답 서버 (`-z`, `-q`)

CI·컨테이너 시작 스크립트에서 DB/API 포트가 열릴 때까지 기다리거나, 헬스체크·웹훅 확인용 임시 HTTP 응답을 바로 띄울 수 있습니다.

```bash
# 대상 포트(예: PostgreSQL 5432)가 열릴 때까지 대기
until gonc -z -w 1 127.0.0.1 5432; do sleep 1; done
echo "Service is ready!"

# 1회용 간이 HTTP 200 응답 서버 (응답 전송 후 1초 뒤 종료)
printf "HTTP/1.1 200 OK\r\nContent-Length: 3\r\n\r\nok\n" | gonc -l -p 8080 -q 1
```

---

## 출처 및 라이선스 / Origin & License

- 이 프로젝트는 [opencoff/go-nc](https://github.com/opencoff/go-nc)에서 출발해 개편되었습니다.
- 라이선스는 [LICENSE](LICENSE)(GPLv2)를 따릅니다.
