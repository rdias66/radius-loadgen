# Reference

Back to the [README](README.md).

- [REST API](#rest-api)
- [Command line tools](#command-line-tools)
- [Running without Docker](#running-without-docker)
- [Environment variables](#environment-variables)
- [Docker stack](#docker-stack)

## REST API

The base URL is `http://127.0.0.1:8080`. Every response is JSON. Durations in
requests are Go duration strings such as `"30s"` or `"1m"`. Errors have the form
`{"error":"..."}`. There is no authentication.

The responses below are captures from the Docker stack.

| method and path | purpose |
|-----------------|---------|
| [`GET /health`](#get-health) | liveness |
| [`POST /api/simulation/start`](#post-apisimulationstart) | start a run |
| [`GET /api/simulation/status`](#get-apisimulationstatus) | state and live settings |
| [`PUT /api/simulation/config`](#put-apisimulationconfig) | change a running run |
| [`POST /api/simulation/stop`](#post-apisimulationstop) | stop a run |
| [`GET /api/metrics/snapshot`](#get-apimetricssnapshot) | counters and latency |
| [`GET /api/logs`](#get-apilogs) | subscriber events from the database |

### GET /health

```bash
curl http://127.0.0.1:8080/health
```

```json
{"status":"ok"}
```

### POST /api/simulation/start

```bash
curl -X POST http://127.0.0.1:8080/api/simulation/start \
  -H 'Content-Type: application/json' \
  -d '{"workers":10,"rps":50,"ramp":"5s","session_duration":"10s","accounting_enabled":true}'
```

```json
{"status":"started"}
```

The body must be a JSON object; `{}` takes every default.

| field | default | meaning |
|-------|---------|---------|
| `workers` | `10` | concurrent send loops |
| `rps` | `100` | target logins per second, all workers together |
| `ramp` | `"30s"` | time to rise from 5% to 100% of `rps`; `"0s"` starts at full rate |
| `accounting_enabled` | `false` | send accounting for accepted logins |
| `session_duration` | `"60s"` | time until `Stop`; `"0s"` keeps sessions open until the run stops |
| `interim_interval` | `"60s"` | time between `Interim-Update`s; `"0s"` sends none |
| `bad_auth_rate` | `0` | fraction (0 to 1) of requests with a wrong password |
| `dup_mac_rate` | `0` | fraction (0 to 1) of requests that reuse a shared MAC |
| `collision_pool_size` | `20` | number of shared MACs, at most 100000; `0` means 20 |
| `max_in_flight` | `1000` | `Access-Request`s awaiting a reply; requests due above it are counted as `skipped`; `0` means 1000 |

`session_duration` and `max_in_flight` can only be set here.

The stack rejects a login whose MAC has an open session under another user, so
`dup_mac_rate` produces rejects only with `accounting_enabled`.

Errors: `409` while a run is active, `400` for invalid input.

```json
{"error":"start: simulation is already running"}
```

```json
{"error":"engine config: rps must be positive, got -1"}
```

### GET /api/simulation/status

```bash
curl http://127.0.0.1:8080/api/simulation/status
```

```json
{"state":"running","workers":10,"rps":50,"bad_auth_rate":0,"dup_mac_rate":0,"interim_interval":"1m0s"}
```

`state` is `stopped`, `running` or `stopping`. When stopped:

```json
{"state":"stopped","workers":0,"rps":0,"bad_auth_rate":0,"dup_mac_rate":0,"interim_interval":"0s"}
```

### PUT /api/simulation/config

```bash
curl -X PUT http://127.0.0.1:8080/api/simulation/config \
  -H 'Content-Type: application/json' \
  -d '{"rps":80,"bad_auth_rate":0.05,"dup_mac_rate":0.05,"interim_interval":"30s"}'
```

```json
{"state":"running","workers":10,"rps":80,"bad_auth_rate":0.05,"dup_mac_rate":0.05,"interim_interval":"30s"}
```

All four fields are optional; an omitted field is unchanged. A new
`interim_interval` applies to sessions opened after the change.

Errors: `409` when no run is active, `400` for invalid input.

```json
{"error":"update config: simulation is not running"}
```

### POST /api/simulation/stop

```bash
curl -X POST http://127.0.0.1:8080/api/simulation/stop
```

```json
{"status":"stopped"}
```

The response arrives after open sessions have been sent their `Stop`.
`409` when no run is active:

```json
{"error":"stop: simulation is not running"}
```

### GET /api/metrics/snapshot

```bash
curl http://127.0.0.1:8080/api/metrics/snapshot
```

A run with 5% wrong passwords and duplicate MACs, after it was stopped:

```json
{"duration_seconds":26.210475437,"workers":10,"target_rps":80,"actual_rps":50.32339085837545,"sent":1319,"accepted":1285,"rejected":34,"timeout":0,"error":0,"skipped":0,"latency_p50_ms":10.375,"latency_p95_ms":51.5,"latency_p99_ms":1000,"latency_max_ms":1013.571,"latency_mean_ms":39.66236163760424}
```

| field | meaning |
|-------|---------|
| `duration_seconds` | run time, fixed once the run is stopped |
| `workers`, `target_rps` | current settings |
| `actual_rps` | `sent` divided by the run time |
| `sent` | `Access-Request`s with an outcome: the sum of the next four |
| `accepted`, `rejected` | answered with `Access-Accept` or `Access-Reject` |
| `timeout`, `error` | no reply in 5 s, or another failure |
| `skipped` | not sent because `max_in_flight` was reached |
| `latency_p50_ms`, `latency_p95_ms`, `latency_p99_ms` | percentiles, within 1.6% |
| `latency_max_ms`, `latency_mean_ms` | maximum and mean |

Latency covers answered requests only, accepted or rejected. The stack delays
every `Access-Reject` by 1 s (`reject_delay`), which raises the high percentiles
when there are rejects. Accounting packets are not counted.

The counters stay after a run stops and reset at the next start. Before the
first run every field is `0`.

### GET /api/logs

Events recorded by FreeRADIUS in PostgreSQL, newest first. They remain across
runs. An API started with `--users-file` has no database and answers `501`.

| query parameter | meaning |
|-----------------|---------|
| `limit` | rows to return, default 50, maximum 1000 |
| `username` | exact user name |
| `event` | `Login OK`, `Login incorrect`, `Session start` or `IP released` |

```bash
curl 'http://127.0.0.1:8080/api/logs?limit=2&username=loaduser0001'
```

```json
[{"event_time":"2026-12-25T03:29:16.681365Z","event":"Login OK","username":"loaduser0001","mac":"2a:ab:be:63:92:99"},{"event_time":"2026-12-25T03:29:16Z","event":"Session start","username":"loaduser0001","mac":"2a:ab:be:63:92:99","framed_ip":"10.100.3.231/32","session_id":"20a68b8e-0fe2-4f3a-9d33-ade2226d7357"}]
```

```bash
curl 'http://127.0.0.1:8080/api/logs?limit=1&event=IP%20released'
```

```json
[{"event_time":"2026-12-25T03:29:20Z","event":"IP released","username":"loaduser0618","mac":"9e:66:45:5c:ad:0f","framed_ip":"10.100.2.108/32","session_id":"7b103dcb-e1bf-47d4-9422-b66e4cf22541","session_time_s":10,"input_octets":75916938,"output_octets":25158914,"terminate_cause":""}]
```

## Command line tools

| tool | what it does |
|------|--------------|
| `loadgen` | one run from the command line, with a report at the end |
| `api` | the REST server |
| `seed` | creates test users in the `radcheck` table |

A short demo run in the Docker stack (not the benchmark):

```bash
docker compose --profile loadgen run --rm --entrypoint loadgen api --duration 60s
```

```
=== radius-loadgen results ===
duration:     60.0s
workers:      10
target RPS:   100
actual RPS:   74.8

sent:         4486
accepted:     4486  (100.0%)
rejected:     0  (0.0%)
timeout:      0  (0.0%)
error:        0  (0.0%)
skipped:      0  (in-flight cap)

latency (ms), accepted and rejected only; timeouts and errors are not measured:
  p50:        10.62
  p95:        20.25
  p99:        40.50
  max:        71.12
  mean:       11.92
```

Logs go to standard error and the report to standard output. Without
`--duration`, `Ctrl+C` ends the run. `loadgen` always sends accounting.

### loadgen flags

| flag | default | meaning |
|------|---------|---------|
| `--host` | `$RADIUS_HOST`, else `localhost` | RADIUS server host name or IP address |
| `--port` | `1812` | authentication port |
| `--acct-port` | `1813` | accounting port |
| `--secret` | `$RADIUS_SECRET`, else `localtesting123` | shared secret |
| `--seed-dsn` | `$SEED_DSN` | PostgreSQL DSN to load the users from |
| `--users-file` | none | CSV file with the users, instead of a database; see [Users file](#users-file) |
| `--workers` | `10` | concurrent send loops |
| `--rps` | `100` | target requests per second, all workers together |
| `--duration` | `0` | run time; `0` runs until interrupted |
| `--ramp` | `30s` | time to rise from 5% to 100% of `--rps` |
| `--session-duration` | `1m0s` | time until `Stop`; `0` keeps sessions open until shutdown |
| `--interim-interval` | `1m0s` | time between `Interim-Update`s; `0` sends none |
| `--max-in-flight` | `1000` | `Access-Request`s awaiting a reply; requests due above it are skipped; `0` means 1000 |
| `--bad-auth-rate` | `0` | fraction (0 to 1) of requests with a wrong password |
| `--dup-mac-rate` | `0` | fraction (0 to 1) of requests that reuse a shared MAC |
| `--collision-pool-size` | `20` | number of shared MACs used by `--dup-mac-rate` |
| `--nas-pool` | `127.0.0.1` | comma-separated values for `NAS-IP-Address`, used in turn |
| `--log-level` | `info` | `debug`, `info`, `warn` or `error` |
| `--log-format` | `text` | `text` or `json` |

`--nas-pool` changes only the attribute in the packet. The UDP source address is
always that of the machine running the tool.

### api flags

| flag | default | meaning |
|------|---------|---------|
| `--api-addr` | `:8080` | HTTP listen address |
| `--host` | `$RADIUS_HOST`, else `localhost` | RADIUS server host name or IP address |
| `--port` | `1812` | authentication port |
| `--acct-port` | `1813` | accounting port |
| `--secret` | `$RADIUS_SECRET`, else `localtesting123` | shared secret |
| `--seed-dsn` | `$SEED_DSN` | PostgreSQL DSN for users and event logs |
| `--users-file` | none | CSV file with the users, instead of a database; see [Users file](#users-file) |
| `--nas-pool` | `127.0.0.1` | comma-separated values for `NAS-IP-Address`, used in turn |
| `--log-level` | `info` | `debug`, `info`, `warn` or `error` |
| `--log-format` | `text` | `text` or `json` |

Run settings (rate, ramp and so on) are given to the start endpoint, not as
flags.

### seed flags

| flag | default | meaning |
|------|---------|---------|
| `--dsn` | `$SEED_DSN` | PostgreSQL DSN; required unless `--dry-run` |
| `--count` | `100` | number of users |
| `--prefix` | `loaduser` | user names are `<prefix>0001`, `<prefix>0002`, ... |
| `--password` | `testpass` | password of every seeded user |
| `--dry-run` | `false` | print the SQL and exit |

Running `seed` again does not duplicate users.

### Users file

`loadgen` and `api` need test users. They read them from a PostgreSQL `radcheck`
table or, with `--users-file`, from a CSV file with one `username,password` per
line:

```
alice,secret1
bob,"a password, with a comma"
```

- Spaces are part of the value. A first line `username,password` is skipped.
- The passwords are in clear text, so keep the file private.
- `--users-file` replaces `SEED_DSN`. Giving both `--users-file` and
  `--seed-dsn` is an error.

## Running without Docker

You need Go 1.25 or later. With the stack from the Quick Start running:

```bash
go run ./cmd/seed --dsn "postgres://radius:localpass@localhost:5432/radius?sslmode=disable" --count 1000
```

```bash
go run ./cmd/loadgen --seed-dsn "postgres://radius:localpass@localhost:5432/radius?sslmode=disable" --rps 50 --ramp 5s --duration 20s
```

```bash
go run ./cmd/api --seed-dsn "postgres://radius:localpass@localhost:5432/radius?sslmode=disable" --api-addr 127.0.0.1:8081
```

```bash
go run ./cmd/seed --count 50 --dry-run
```

Port 8081 is used because the stack's own API holds 8080.

Against another RADIUS server, use a [users file](#users-file) or a PostgreSQL
`radcheck` table with `Cleartext-Password` rows. The tools send PAP only, and
open an accounting session only when `Access-Accept` carries
`Framed-IP-Address`.

## Environment variables

Read by the Go tools:

| variable | used by | meaning |
|----------|---------|---------|
| `RADIUS_HOST` | `loadgen`, `api` | default for `--host` |
| `RADIUS_SECRET` | `loadgen`, `api` | default for `--secret` |
| `SEED_DSN` | all three | default for `--seed-dsn` and `--dsn`; ignored with `--users-file` |

Read by Docker Compose, from the shell or a `.env` file. The stack starts
without one. To change a value, copy the example and edit it:

```bash
cp .env.example .env
```

Replace every `CHANGE_ME` value in the copy. Database passwords are set when the
database volume is first created.

| variable | default | meaning |
|----------|---------|---------|
| `API_PORT` | `8080` | API port on 127.0.0.1 |
| `RADIUS_AUTH_PORT`, `RADIUS_ACCT_PORT` | `1812`, `1813` | published RADIUS ports |
| `RADIUS_SECRET` | `localtesting123` | shared secret |
| `RADIUS_HEALTH_SECRET` | a placeholder | secret and password of the health check |
| `RADIUS_NET_SUBNET` | `172.29.0.0/16` | stack network; the server accepts clients from it |
| `RADIUS_SERVER_NAME` | `freeradius-1` | `server` field of `events.jsonl` |
| `TZ` | `UTC` | time zone of FreeRADIUS |
| `DEBUG` | `false` | `true` runs `freeradius -X` |
| `POSTGRES_DB`, `POSTGRES_USER`, `POSTGRES_PASSWORD` | `radius`, `radius`, `localpass` | database |
| `POSTGRES_LOCAL_PORT` | `5432` | published PostgreSQL port |
| `POSTGRES_REPLICA_LOCAL_PORT` | `5433` | port of the `ha` profile's PostgreSQL |
| `PG_MAX_CONNECTIONS`, `PG_SHARED_BUFFERS`, `PG_WORK_MEM`, `PG_EFFECTIVE_CACHE` | `50`, `128MB`, `4MB`, `512MB` | PostgreSQL tuning |
| `PGBOUNCER_POOL_MODE` | `transaction` | keep `transaction` |
| `PGBOUNCER_MAX_CLIENT_CONN` | `100` | client connection limit |
| `PGBOUNCER_DEFAULT_POOL_SIZE`, `PGBOUNCER_MIN_POOL_SIZE`, `PGBOUNCER_RESERVE_POOL_SIZE` | `5`, `1`, `2` | pool sizes |
| `IPPOOL_PRESET` | `private` | `private` (10.100.0.0/17) or `cgnat` (100.64.0.0/17) |
| `IPPOOL_START`, `IPPOOL_END` | from the preset | override the address range |
| `IPPOOL_NAME` | `local` | keep `local`; the server configuration uses that name |
| `REDIS_PORT`, `REDIS_PASSWORD`, `REDIS_MAXMEMORY`, `RADIUS_CACHE_TTL` | `6379`, `localredis`, `64mb`, `300` | `cache` profile |
| `RADIUS_TEST_HOST` | `freeradius` | target of the test container |

## Docker stack

| profile | adds |
|---------|------|
| none | FreeRADIUS 3.2.7, PostgreSQL 16, pgBouncer |
| `loadgen` | a one-time user seeder and the API |
| `testing` | a container with `radtest` and the test scripts |
| `cache` | a Redis container. The FreeRADIUS configuration does not use it yet |
| `ha` | a second PostgreSQL on port 5433. It is not set up as a replica: it does not replicate |

### Checks

With the `loadgen` profile running, this starts a short run and checks the
results in the API and the database:

```bash
sh infra/scripts/tests/api-smoke.sh
```

With the `testing` profile, these check single logins and the event output:

```bash
docker compose --profile testing up -d
docker compose --profile testing exec radtest-tool sh /tests/smoke.sh
docker compose --profile testing exec radtest-tool sh /tests/events.sh
```

The test container installs its packages when it starts, so wait for
`radtest-tool ready` in its log. In Git Bash, run `export MSYS_NO_PATHCONV=1`
first, here and for the `tail` commands below, so that container paths are not
rewritten.

### Event output

FreeRADIUS writes two files to the `radius-loadgen-events` volume. It does not
log to standard output.

| file | content |
|------|---------|
| `radius.log` | server log lines, including logins and IP pool events |
| `events.jsonl` | one JSON object per event, with the reject reason |

```bash
docker compose exec freeradius tail -n 20 /var/log/freeradius/events/radius.log
docker compose exec freeradius tail -n 20 /var/log/freeradius/events/events.jsonl
```

One line of each:

```
Fri Dec 25 03:31:52 2026 : Auth: (20479) Login incorrect (Duplicate MAC 02:EE:00:01:E3:A6 in use by ghost-E3A6): [testuser] (from client docker_internal port 7 cli 02:EE:00:01:E3:A6)
```

```json
{"v":1,"ts":"2026-12-25T03:31:53.978400Z","server":"freeradius-1","type":"acct","result":"stop","reason":"","user":"ghost-E3A6","mac":"02:EE:00:01:E3:A6","nas_ip":"10.255.0.1","nas_name":"docker_internal","nas_port":"7","framed_ip":"","session_id":"evt-ghost-E3A6","acct":{"session_time_s":5,"input_octets":100,"output_octets":200,"terminate_cause":"User-Request"}}
```

To remove the stack and its data:

```bash
docker compose --profile '*' down -v
```
