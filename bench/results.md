# Benchmark: sustained logins per second

One machine ran the whole Docker stack and the load generator. A "login" is one
Access-Request answered with Access-Accept, followed by an Accounting Start and,
30 s later, an Accounting Stop.

## Result

**250 logins/s**, held in three separate runs of five minutes each, with the
stack as shipped. The next rate tried, 275, failed all three of its runs.

| run at 250 | actual logins/s | p50 ms | p95 ms | p99 ms | failed requests | Starts/s | Stops/s |
|---|---|---|---|---|---|---|---|
| 1 | 250.0 | 7.8 | 138 | 508 | 0 | 250.0 | 250.0 |
| 2 | 250.0 | 10.9 | 348 | 1392 | 0 | 250.0 | 249.9 |
| 3 | 250.0 | 8.1 | 138 | 648 | 0 | 250.1 | 250.0 |

Read it with these limits:

- **There is little margin at 250.** Every run had short stalls in which
  requests queued behind the database, and the stack then caught up. A 60 s
  search run at 250 caught such a stall and failed. 200 and 225 also stalled,
  but passed every run in the table below.
- One machine ran everything, so other programs on it matter. See
  [Other load on the machine](#other-load-on-the-machine).
- Latency is for answered Access-Requests only. The percentiles are cumulative
  from the start of the run, so they include the 10 s ramp and the warm-up.

### Before and after the pool index

The first version of this benchmark (2026-12-25, same machine) ran without an
index on `radippool (pool_key, nasipaddress)`. It confirmed 150 logins/s over
60 s, but 150 failed over 300 s because Accounting fell behind. The index
was added in [pull request #2](https://github.com/rdias66/radius-loadgen/pull/2)
and is in release `v0.1.0`. All figures here are with the index.

## What "sustained" means here

A step passes only if all of these hold. `bench/verdict.sh` applies them and
`sh bench/verdict_test.sh` tests them.

- The measured window is at least 60 s (300 s for the result above). It starts
  45 s after the run starts (10 s ramp, 30 s session, 5 s margin), so it holds
  Access-Requests, Starts and Stops at their full rate.
- The login rate, the Accounting Start rate and the Accounting Stop rate in the
  window are each within 5% of the target.
- Timeouts, errors, rejects and skipped requests are together under 0.1% of
  requests in the window.
- `radius.log` has no IP allocation failure and no `No connections available`.
- After the run is stopped, `radacct` has one row per accepted login and every
  row has a Stop, both within 0.1%.

## How to repeat it

```bash
docker compose --profile loadgen up -d --build
BENCH_ALLOW_RESET=1 WINDOW=300 sh bench/run.sh 250 250 250
```

The script runs on Linux and on Git Bash, and needs `curl`, `git` and `docker`.
**Each step deletes `radacct`, `radpostauth`, the IP leases and `radius.log` in
the stack it runs against**, so use a disposable one. Before each step it also
restarts FreeRADIUS, runs `VACUUM FULL` on the pool table and forces a
checkpoint, so that earlier steps do not slow later ones. It writes a report to
`bench/run.md.tmp`. `COMPOSE`, `WINDOW`, `RAMP`, `SESSION`, `WORKERS` and `OUT`
can be set in the environment.

## Environment

| item | value |
|---|---|
| Stack, load generator and script | release `v0.1.0`, as merged in pull request #2 |
| Date (UTC) | 2026-12-28 |
| CPU | AMD Ryzen 5 5500, 12 logical CPUs |
| RAM | 31.9 GiB |
| OS | Windows 11 (build 26300), script run from Git Bash |
| Docker | 29.1.2, Docker Desktop, kernel 6.6.87.2-microsoft-standard-WSL2 |
| Docker limits | 12 CPUs and 15.55 GiB for the Docker VM; no per-container CPU or memory limit |
| FreeRADIUS | 3.2.7; thread pool 5 to 32 threads; `max_requests` 16384; SQL pool 5 to 32 connections |
| PostgreSQL | 16.13; `max_connections` 50; `shared_buffers` 128MB; `work_mem` 4MB; `fsync` on; `synchronous_commit` on; `log_connections` on |
| pgBouncer | 1.26.2; transaction mode; `default_pool_size` 5 plus `reserve_pool_size` 2; `max_client_conn` 100 |
| IP pool | 32766 addresses (default range, not enlarged); lease 120 s |
| Subscribers | 1000, used round-robin |
| Load generator | `api` container over the Docker network; 50 workers; ramp 10 s; session 30 s; no interim updates; `max_in_flight` 1000; log level `info`; no bad-password or duplicate-MAC traffic |

The load generator shares the CPUs, memory and disk with the server.

The session is 30 s, not the API default of 60 s. It makes the same three
packets per login, lets Stops begin sooner, and keeps the default pool large
enough for every rate tried.

### Other load on the machine

Other programs used 0.5 to 1.0 of a CPU core on average during the runs that
passed. During the first two runs at 275 a web browser was busier (1.4 and 1.6
cores for all other programs). The third run at 275 was made on an idle desktop
(0.13 of a core) and failed too.

An earlier search at 200, 250 and 300 was discarded because a game was running.
All three rates failed in it, including 200.

## All runs

Every measured step apart from that discarded search, in the order run. Rejected
and error counts are for the window. "rows/accepted/open" is the check after the
run is stopped: `radacct` rows, accepted logins and rows without a Stop.

| run | target | actual logins/s | window s | rejected / timeout / error / skipped | p50 ms | p95 ms | p99 ms | Starts/s | Stops/s | rows/accepted/open | pool failures | verdict |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| search, 60 s | 200 | 200.0 | 61.99 | 0/0/0/0 | 6.7 | 9.6 | 15.4 | 200.0 | 200.0 | 20585/20585/0 | 0 | pass |
| search, 60 s | 250 | 263.9 | 61.96 | 0/0/0/135 | 49.5 | 4672.0 | 4800.0 | 367.4 | 284.7 | 25286/25286/1 | 0 | fail |
| search, 60 s | 300 | 254.2 | 61.07 | 0/4781/0/3780 | 616.0 | 4800.0 | 4928.0 | 112.8 | 37.3 | 21606/21606/696 | 0 | fail |
| 300 s | 200 | 200.0 | 304.56 | 0/0/0/0 | 6.9 | 142.0 | 348.0 | 200.1 | 200.1 | 69201/69201/0 | 0 | pass |
| 300 s | 200 | 200.0 | 301.67 | 0/0/0/0 | 9.4 | 198.0 | 712.0 | 200.0 | 200.0 | 68545/68545/1 | 0 | pass |
| 300 s | 200 | 200.0 | 302.22 | 0/0/0/0 | 8.1 | 142.0 | 284.0 | 199.4 | 196.3 | 68656/68656/0 | 0 | pass |
| 300 s | 225 | 225.0 | 304.55 | 0/0/0/0 | 7.9 | 121.0 | 194.0 | 225.0 | 225.0 | 77747/77747/0 | 0 | pass |
| 300 s | 225 | 224.9 | 304.08 | 0/0/0/0 | 7.6 | 130.0 | 500.0 | 221.6 | 220.4 | 77688/77688/0 | 0 | pass |
| 300 s | 225 | 225.0 | 304.13 | 0/0/0/0 | 7.3 | 117.0 | 396.0 | 225.0 | 224.9 | 77648/77648/0 | 0 | pass |
| 300 s | 250 | 250.0 | 301.42 | 0/0/0/0 | 7.8 | 138.0 | 508.0 | 250.0 | 250.0 | 85615/85615/3 | 0 | pass |
| 300 s | 250 | 250.0 | 301.89 | 0/0/0/0 | 10.9 | 348.0 | 1392.0 | 250.0 | 249.9 | 85742/85742/2 | 0 | pass |
| 300 s | 250 | 250.0 | 301.70 | 0/0/0/0 | 8.1 | 138.0 | 648.0 | 250.1 | 250.0 | 85680/85680/1 | 0 | pass |
| 300 s | 275 | 270.1 | 301.63 | 0/0/0/934 | 71.0 | 3616.0 | 4544.0 | 234.8 | 218.8 | 93333/93333/1924 | 0 | fail |
| 300 s | 275 | 271.2 | 302.03 | 0/0/0/1131 | 56.5 | 4000.0 | 4544.0 | 270.9 | 233.2 | 93316/93316/1281 | 0 | fail |
| 300 s | 275 | 272.9 | 303.42 | 0/441/0/604 | 8.1 | 2976.0 | 4000.0 | 261.9 | 202.3 | 93698/93698/464 | 0 | fail |

Over the whole run, including ramp and drain, passing runs had no rejects,
timeouts, errors or skipped requests.

## What limited it

**Logins queueing for the same free address, each holding it through a disk
sync.** To allocate an address, FreeRADIUS locks the first free row of
`radippool` and updates it. The lock is held until PostgreSQL has synced the
commit to disk. The image ships `skip_locked = ""`, so logins that arrive
together wait for the same row instead of taking the next one.

Two changes were tried to test this, alone and together. Each is a single 60 s
run at 300 logins/s, with the change made only in the throwaway stack. They are
**not** part of the result.

| change | Starts/s | Stops/s | p95 ms | p99 ms | PostgreSQL CPU, mean cores | verdict |
|---|---|---|---|---|---|---|
| none (shipped) | 280.1 | 278.7 | 324.0 | 648.0 | 1.3 | fail |
| `skip_locked = "SKIP LOCKED"` in the pool queries | 300.0 | 300.0 | 11.6 | 47.5 | 1.3 | pass |
| `synchronous_commit = off` | 300.3 | 300.0 | 67.0 | 77.0 | 1.8 | pass |
| both | 299.9 | 299.9 | 5.7 | 8.4 | 1.0 | pass |

Removing either half of the problem was enough for 300 to pass for 60 s. Neither
was tried over 300 s, so the stack is **not** shown to sustain 300 with them.
`synchronous_commit = off` can lose the last commits in a crash, so it is a test
here and not advice.

Other evidence:

- In the shipped run above, a disk sync took 0.97 ms on average, and most busy
  connections were waiting for one (`WALSync`, `WALWrite`). The row lock waits
  (`transactionid`) were on the allocation query.
- CPU was not the limit: PostgreSQL used a mean of 0.9 to 1.4 cores in the 300 s
  runs, and every other container under 1. The host has 12.
- When it stalled, pgBouncer's mean wait for a server connection rose from well
  under 1 ms to about 10 ms, FreeRADIUS reached its 33 threads and logged
  `requests have been waiting in the processing queue`.
- There were no UDP receive errors.

The index removed the earlier limit. The two statements that scanned all 32766
rows now use it:

| statement | when | without the index | with the index |
|---|---|---|---|
| `allocate_existing` | every Access-Request | 9.0 ms | 0.4 ms |
| `start_update` | every Accounting Start | 4.4 ms | 0.1 ms |

Times are from `EXPLAIN ANALYZE` on an idle database, with 18244 addresses used
without the index and 30970 with it.

Accounting falls behind first: logins can all be answered while Starts and Stops
queue. The load generator's own counters do not include Accounting, which is why
the script checks the database.

## Bad Message-Authenticator

FreeRADIUS drops both kinds of bad request without replying. Repeat with
`sh bench/msgauth.sh` against a running stack (needs Go). Two passes gave the
same result.

| request | reply within 5 s | `radius.log` |
|---|---|---|
| valid Message-Authenticator (control) | Access-Accept | `Allocated IP` and `Auth: Login OK` |
| corrupted Message-Authenticator | none | one `Info` line, below |
| no Message-Authenticator | none | nothing at the shipped log level |

```
Fri Dec 25 03:21:42 2026 : Info: Dropping packet without response because of error: Received packet from 172.29.0.1 with invalid Message-Authenticator!  (Shared secret is incorrect.) (from client docker_internal)
```

"Shared secret is incorrect" is the server's wording; the secret was correct and
only the signature was altered. The line is logged as `Info`, so a filter on
`Error` or `Warning` misses it. A client that omits the attribute leaves no
trace in `radius.log`. `clients.conf` sets
`require_message_authenticator = true`.

## `make bench` is something else

`make bench` runs the Go micro-benchmarks (`BenchmarkRecord` and
`BenchmarkRecordParallel`, the metrics recorder) in one process. It starts no
server and sends no packets, so its numbers say nothing about logins per second.
