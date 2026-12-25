# Benchmark: sustained logins per second

One machine ran the whole Docker stack and the load generator. A "login" is one
Access-Request answered with Access-Accept, followed by an Accounting Start and,
30 s later, an Accounting Stop.

## Result

**150 logins/s**, confirmed by three fresh runs of 62 s each, with the stack as
shipped.

Read it with these limits:

- It is a 60 s figure. In a single 300 s run, **150 logins/s did not hold**:
  logins were still all answered, but Accounting fell behind (127 Starts/s and
  100 Stops/s). The likely reason is that the pool lookups described below get
  more expensive as more addresses are used; table growth may add to it. This
  was not isolated.
- **100 logins/s** held for 302 s in a single run. No rate between 100 and 150
  was tried over 300 s.
- 175 logins/s passed two runs of three, and 200 logins/s passed one of three.
  One run at 225 failed.

| confirmation run at 150 | actual logins/s | p50 ms | p95 ms | p99 ms | failed requests |
|---|---|---|---|---|---|
| 1 | 149.7 | 14.1 | 824 | 1200 | 0 |
| 2 | 149.8 | 19.2 | 170 | 250 | 0 |
| 3 | 150.0 | 15.9 | 130 | 190 | 0 |

Latency is for answered Access-Requests only. The percentiles are cumulative from
the start of the run, so they include the 10 s ramp and the warm-up.

## What "sustained" means here

A step passes only if all of these hold. `bench/verdict.sh` applies them and
`sh bench/verdict_test.sh` tests them.

- The measured window is at least 60 s. It starts 45 s after the run starts
  (10 s ramp, 30 s session, 5 s margin), so it holds Access-Requests, Starts
  and Stops at their full rate.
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
BENCH_ALLOW_RESET=1 sh bench/run.sh 150 150 150
```

The script runs on Linux and on Git Bash, and needs `curl`, `git` and `docker`.
**Each step deletes `radacct`, `radpostauth`, the IP leases and `radius.log` in
the stack it runs against**, so use a disposable one. Before each step it also
restarts FreeRADIUS, runs `VACUUM FULL` on the pool table and forces a
checkpoint, so that earlier steps do not slow later ones. It writes a report to
`bench/run.md.tmp`. `COMPOSE`, `WINDOW`, `RAMP`, `SESSION`, `WORKERS` and `OUT`
can be set in the environment.

## Environment

The commit hashes in this file refer to the development history, which this
repository may not include.

| item | value |
|---|---|
| Stack and load generator | commit `d7221e7` |
| Benchmark script | commit `b678e0e` (first search steps: `a823e79`) |
| Date (UTC) | 2026-12-25 |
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

## All runs

Every measured step, in the order run. Rejected and error counts are for the
window. "rows/accepted/open" is the check after the run is stopped: `radacct`
rows, accepted logins and rows without a Stop.

| run | target | actual logins/s | window s | rejected / timeout / error / skipped | p50 ms | p95 ms | p99 ms | Starts/s | Stops/s | rows/accepted/open | pool failures | verdict |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| search | 200 | 200.0 | 63.07 | 0/0/0/0 | 11.9 | 53.5 | 99.0 | 200.3 | 200.3 | 20822/20822/0 | 0 | pass |
| search | 400 | 301.4 | 62.75 | 0/818/0/6656 | 1776.0 | 4800.0 | 4928.0 | 4.5 | 2.1 | 32176/32927/1724 | 765 | fail |
| search | 300 | 299.0 | 66.67 | 0/0/0/0 | 105.0 | 808.0 | 1360.0 | 77.3 | 11.2 | 32492/32492/749 | 0 | fail |
| search | 250 | 242.3 | 64.12 | 0/1308/0/515 | 568.0 | 2848.0 | 4800.0 | 66.3 | 6.3 | 24008/24524/834 | 0 | fail |
| search | 225 | 224.3 | 61.95 | 0/0/0/0 | 25.2 | 130.0 | 174.0 | 210.3 | 204.8 | 23524/23524/0 | 0 | fail |
| confirm 200 | 200 | 184.1 | 61.69 | 0/2564/0/8 | 984.0 | 4544.0 | 4672.0 | 0.0 | 0.0 | 16672/16672/1792 | 0 | fail |
| confirm 200 | 200 | 200.2 | 61.54 | 0/0/0/0 | 16.2 | 115.0 | 154.0 | 199.7 | 199.5 | 20622/20622/0 | 0 | pass |
| confirm 200 | 200 | 190.5 | 62.05 | 0/0/0/0 | 21.2 | 428.0 | 2976.0 | 140.9 | 126.8 | 20899/20899/1 | 0 | fail |
| confirm 175 | 175 | 174.9 | 63.41 | 0/0/0/0 | 93.0 | 170.0 | 230.0 | 169.4 | 169.1 | 18349/18349/0 | 0 | pass |
| confirm 175 | 175 | 174.8 | 62.27 | 0/0/0/0 | 99.0 | 254.0 | 396.0 | 113.5 | 87.9 | 18254/18254/0 | 0 | fail |
| confirm 175 | 175 | 175.0 | 62.44 | 0/0/0/0 | 21.2 | 162.0 | 300.0 | 177.6 | 179.1 | 18244/18244/0 | 0 | pass |
| confirm 150 | 150 | 149.7 | 62.07 | 0/0/0/0 | 14.1 | 824.0 | 1200.0 | 148.1 | 145.9 | 15653/15653/0 | 0 | pass |
| confirm 150 | 150 | 149.8 | 62.84 | 0/0/0/0 | 19.2 | 170.0 | 250.0 | 149.5 | 149.6 | 15669/15669/0 | 0 | pass |
| confirm 150 | 150 | 150.0 | 62.10 | 0/0/0/0 | 15.9 | 130.0 | 190.0 | 151.5 | 151.0 | 15533/15533/0 | 0 | pass |
| 300 s | 150 | 149.5 | 305.70 | 0/0/0/0 | 130.0 | 292.0 | 872.0 | 126.8 | 100.1 | 52064/52064/536 | 0 | fail |
| 300 s | 100 | 100.0 | 302.01 | 0/0/0/0 | 14.9 | 134.0 | 276.0 | 100.0 | 100.0 | 34249/34249/0 | 0 | pass |

The search also ran 100 logins/s for 61 s (commit `a823e79`, pass, p99 48.5 ms,
10049 rows for 10049 logins). The first search steps predate the Start and Stop
rate rule; the 100 and 200 results there meet it too (100.0/100.0 and
200.3/200.3).

Over the whole run, including ramp and drain, passing runs had no rejects,
timeouts, errors or skipped requests. Runs with failures had these totals:
400, 910 timeouts and 7771 skipped; 250, 1308 and 515; the first 200
confirmation, 3837 and 10.

## What limited it

**The database**: two IP pool statements that FreeRADIUS runs as shipped. No
index covers the `(nasipaddress, pool_key)` lookup they make in `radippool`.

| statement | when | plan and time on an idle database, 18244 addresses used |
|---|---|---|
| `allocate_existing` | every Access-Request | sequential scan of 32766 rows, 9.0 ms |
| `start_update` | every Accounting Start | sequential scan of 32766 rows, 4.4 ms |

Evidence:

- By the end of the search and confirmation runs, `pg_stat_user_tables` showed 77143
  sequential scans of `radippool` that read 2.5 billion rows. The
  `radippool_nasipaddress` index had returned another 5.4 billion entries: the
  load generator sends one NAS address, so that index selects every used row.
- PostgreSQL used the most CPU: a mean of 1.3 to 3.9 cores across the runs at
  150 to 300, against at most 1 core each for FreeRADIUS and the load
  generator and under 0.5 for pgBouncer. The host has 12.
- Failing runs show the queue building behind it. FreeRADIUS reached its
  33 threads and logged `requests have been waiting in the processing queue`
  and `Ignoring duplicate packet` errors. pgBouncer's mean transaction time and
  wait for a server connection rose (for example up to 20.5 ms and 15.8 ms
  in the 300 s run at 150, against 1.6 ms and 0.2 ms in the 61 s run at 100).
- PostgreSQL also waited on WAL writes (`WALWrite`, `WALSync`) and on row locks
  (`transactionid`, `tuple`).
- No UDP receive errors and no skipped requests in passing runs.

Accounting falls behind first: logins can all be answered while Starts and Stops
queue. The load generator's own counters do not include Accounting, which is why
the script checks the database.

### Experiments (not part of the result)

Each is a single 62 s run with a change made only in the throwaway stack.

| change | target | Starts/s | Stops/s | p99 ms | PostgreSQL CPU, mean cores | row lock waits seen | verdict |
|---|---|---|---|---|---|---|---|
| none (shipped) | 300 | 77 | 11 | 1360 | 3.9 | yes | fail |
| index on `radippool (pool_key, nasipaddress)` | 300 | 233 | 33 | 1040 | 2.0 | yes | fail |
| index, and `skip_locked = "SKIP LOCKED"` in the pool queries | 300 | 305 | 34 | 520 | 2.0 | none | fail |
| index only | 600 | 40 | 1 | 4544 | 1.9 | yes | fail |

- The index halves PostgreSQL's CPU use and triples the Start rate at 300.
- The image ships `skip_locked = ""`, so concurrent allocations queue on the
  lock of the same free row. `SKIP LOCKED` removed those waits.
- Stops still lagged at 300 with both changes, so the server is **not** shown to
  sustain 300. The cause of that lag was not established. The load generator
  allows 128 Stops in flight, so the tool may be the next limit.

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
