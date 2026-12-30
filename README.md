# radius-loadgen

[![CI](https://github.com/rdias66/radius-loadgen/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/rdias66/radius-loadgen/actions/workflows/ci.yml)

When power returns to a neighbourhood, thousands of subscribers reconnect at
once. Every connection goes through the provider's RADIUS server, which decides
who gets online. radius-loadgen recreates that load in a test environment, so
the provider can see how its systems respond and fix the weak points first.

It is written in Go and plays the part of the provider's access equipment (NAS):
it logs subscribers in, opens accounting sessions and closes them, at a set
request rate.

**[Read the docs](https://docs.rdias.me/radius-loadgen/)**, also
[in Portuguese](https://docs.rdias.me/pt-br/radius-loadgen/).

![A split terminal: login and session events from FreeRADIUS scroll at the top while loadgen runs below, then loadgen prints its report](docs/demo.gif)

A real 10 s run with a target of 50 logins per second, shown in real time. The
actual rate is lower because it includes the 2 s ramp. The events at the top come
from the server's own log. About 5% of the logins are set to use a wrong password.
FreeRADIUS holds each rejection for 1 s, which is why p99 is 1000 ms.

It is for:

- **Internet providers' network teams** who want to know what their systems can
  take.
- **DevOps engineers** who size and tune FreeRADIUS and its database.
- **Go developers** who want a working RADIUS client and load generator to read
  or adapt.

A single test packet shows that a login works. It does not show what happens at
100 logins per second, when the IP pool fills and accounting writes queue up.

The repository includes a Docker stack to test against: FreeRADIUS, PostgreSQL
and pgBouncer, with the load generator behind a REST API.

```mermaid
flowchart LR
    S["Simulator<br/>radius-loadgen"] -->|"RADIUS over UDP"| F["FreeRADIUS"]
    F -->|"users, IP pool, sessions"| P[("PostgreSQL")]
```

## Quick Start

You need Docker with Compose, and `curl`. The commands are for a POSIX shell
(Linux, macOS, Git Bash).

```bash
git clone https://github.com/rdias66/radius-loadgen
cd radius-loadgen
docker compose --profile loadgen up -d --build
```

This builds the image, starts the stack, creates 1000 test users and serves the
API on http://127.0.0.1:8080. No `.env` file is needed.

Start a run of 50 logins per second:

```bash
curl -X POST http://127.0.0.1:8080/api/simulation/start \
  -H 'Content-Type: application/json' \
  -d '{"workers":10,"rps":50,"ramp":"5s","accounting_enabled":true}'
```

```json
{"status":"started"}
```

Let it run for some seconds, then read the metrics:

```bash
curl http://127.0.0.1:8080/api/metrics/snapshot
```

```json
{
  "duration_seconds": 30.131984996,
  "workers": 10,
  "target_rps": 50,
  "actual_rps": 44.636953064278636,
  "sent": 1345,
  "accepted": 1345,
  "rejected": 0,
  "timeout": 0,
  "error": 0,
  "skipped": 0,
  "latency_p50_ms": 8.375,
  "latency_p95_ms": 20.25,
  "latency_p99_ms": 38.5,
  "latency_max_ms": 74.938,
  "latency_mean_ms": 10.385760594795538
}
```

`actual_rps` is the average since the start, so it includes the ramp.

Stop the run, then stop the stack:

```bash
curl -X POST http://127.0.0.1:8080/api/simulation/stop
docker compose --profile loadgen down
```

The stack is for a test machine only. It has default passwords and a default
shared secret, and it publishes RADIUS (1812, 1813/udp) and PostgreSQL (5432)
on all network interfaces. The API has no authentication and listens on
127.0.0.1 only.

## Watch the events

FreeRADIUS logs every login, rejection, and IP address it assigns or releases.
Follow the log while a run is going:

```bash
docker compose exec freeradius tail -f /var/log/freeradius/events/radius.log
```

In Git Bash, run `export MSYS_NO_PATHCONV=1` first. Some lines from a run with
wrong passwords:

```
Wed Dec 30 01:17:58 2026 : Auth: (3909) Login incorrect (pap: Cleartext password does not match "known good" password): [loaduser0427] (from client docker_internal port 4043274308 cli 4e:86:22:28:cc:9f)
Wed Dec 30 01:17:59 2026 : Auth: (3962) Login OK: [loaduser0445] (from client docker_internal port 1895257016 cli de:11:71:27:e9:0a)
2026-12-30 01:17:59 : Info: Released IP 10.100.5.70 (did  cli de:11:71:27:e9:0a user loaduser0445)
```

`events.jsonl`, in the same folder, has the same activity and the session starts
and stops as one JSON object per line, for a script or a log collector. Against
a provider's system, `loadgen` prints a line for each login and session it
simulates, unless it runs with `--log-level warn`. See
[Event output](REFERENCE.md#event-output).

## Install

The Quick Start builds everything in Docker. To run the tools on their own,
download the archive for your system from the
[releases page](https://github.com/rdias66/radius-loadgen/releases). It holds
`loadgen`, `api` and `seed` for Linux, Windows or macOS, and needs nothing else
installed.

With Go 1.25.5 or later you can install the command line tool instead:

```bash
go install github.com/rdias66/radius-loadgen/cmd/loadgen@latest
```

macOS blocks downloaded programs that are not signed, and these are not. To
allow them, run `xattr -d com.apple.quarantine loadgen api seed` in the
extracted folder.

## Test a provider's system

> [!WARNING]
> Run this only against servers you own or have permission to test. It can make
> a server stop answering real subscribers, and it writes login and accounting
> records to the server's database. Use a test server, not production.

The server needs:

- **A client entry** for the address of the machine that runs `loadgen`, with a
  shared secret. In FreeRADIUS, in `clients.conf`:

  ```
  client loadgen {
      ipaddr = 192.0.2.10
      secret = use-your-own-secret
  }
  ```

- **Test users** that can log in with PAP, the only method the tool sends.
- **UDP ports 1812 and 1813** reachable from that machine. Use `--port` and
  `--acct-port` for others.

Put the test users in a file, one `username,password` per line:

```
testuser1,testpass1
testuser2,testpass2
```

Then run it, starting low:

```bash
export RADIUS_SECRET='use-your-own-secret'
loadgen --host radius.example.net --users-file users.csv \
  --rps 10 --ramp 5s --duration 30s --log-level warn
```

From a downloaded archive, run `./loadgen` in the extracted folder. It prints a
report when it ends. Leave out `--log-level warn` to see a line for every login.

If every request is a `timeout`, check the client entry and the secret first:
FreeRADIUS does not answer an unknown client or a wrong secret. Then raise
`--rps` step by step. Watch the server's database as well as the report, because
the report does not count accounting packets.

Accounting is sent only when the server's `Access-Accept` carries a
`Framed-IP-Address`. All flags are in
[REFERENCE.md](REFERENCE.md#loadgen-flags).

## What it does

- Sends PAP `Access-Request` packets with `Message-Authenticator`.
- For each accepted login, sends Accounting `Start`, optional `Interim-Update`,
  and `Stop` when the session expires or the run ends.
- Keeps a steady request rate, with a ramp-up and a cap on requests in flight.
- Injects wrong passwords and duplicate MAC addresses at a set fraction.
- Changes the rate and those fractions while running, through the API.
- Reports accepted, rejected, timed out, failed and skipped requests, and
  latency percentiles.

It runs as an API server (above) or as a command line tool:

```bash
docker compose --profile loadgen run --rm --entrypoint loadgen api --duration 60s
```

It prints a report when it ends; see a
[demo run](REFERENCE.md#command-line-tools).

## Sample report

Three recorded five-minute runs at a target of 250 logins per second:

| run | actual logins/s | p50 ms | p95 ms | p99 ms | failed requests |
|-----|-----------------|--------|--------|--------|-----------------|
| 1 | 250.0 | 7.8 | 138 | 508 | 0 |
| 2 | 250.0 | 10.9 | 348 | 1392 | 0 |
| 3 | 250.0 | 8.1 | 138 | 648 | 0 |

A login is one accepted `Access-Request` with its Accounting `Start` and, 30 s
later, `Stop`. Latency covers answered `Access-Request`s only.

## Performance

- **250 logins/s** was sustained in three of three five-minute runs, and
  accounting kept up. There is little margin at that rate: short stalls
  showed in each run, and a 60 s search run at 250 failed.
- **275 logins/s** failed three of three: accounting fell behind.
- Hardware: AMD Ryzen 5 5500 (12 logical CPUs), 31.9 GiB RAM, Windows 11,
  Docker Desktop. The load generator and the server shared this one machine.
- The limit was the database: logins that arrive together wait to lock the same
  free IP address.
- The latency percentiles above are cumulative from the start of the run, so
  they include the 10 s ramp and the warm-up.

These figures describe this stack on this machine. Method, all runs and the
limiting queries are in [bench/results.md](bench/results.md).

## RADIUS notes

**Message-Authenticator** (CVE-2024-3596). The stack requires it on every
`Access-Request`, and FreeRADIUS does not reply to a bad one:

| request | reply | `radius.log` |
|---------|-------|--------------|
| wrong signature, for example from a wrong shared secret | none | one `Info` line |
| no `Message-Authenticator` | none | nothing at the shipped log level |

The `Info` line reads `Dropping packet without response because of error: ...
invalid Message-Authenticator!  (Shared secret is incorrect.)`. Both cases look
like a timeout on the client. A log filter on `Error` or `Warning` misses them.

To compute the attribute (RFC 3579): set 16 zero bytes, encode the packet, take
HMAC-MD5 of it with the shared secret, write the result into the attribute, and
send without changing anything else.

**Framed-IP-Address.** The simulator returns the address from `Access-Accept` in
every accounting packet. The server needs it to release the address on `Stop`.
If an `Access-Accept` carries no address, no accounting session is opened.

**UDP.** There is no connection and no delivery guarantee. A lost or dropped
packet shows up as a timeout. The RADIUS library retransmits; do not add retries
on top of it.

## Reference

[REFERENCE.md](REFERENCE.md) lists every API endpoint, CLI flag, environment
variable and Compose profile, and how to run the tools without Docker.

## Contributing

Bug reports and small pull requests are welcome; see
[CONTRIBUTING.md](CONTRIBUTING.md).

## License

[MIT](LICENSE), except for the parts adapted from
[FreeRADIUS](https://github.com/FreeRADIUS/freeradius-server), which are under
the [GNU GPL, version 2](LICENSES/GPL-2.0.txt):

- the FreeRADIUS configuration in `infra/freeradius/`
- the `post-auth` query in `infra/scripts/entrypoint-local.sh`
- the RADIUS tables in `infra/postgres/init.sql`
