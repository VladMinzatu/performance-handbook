## The lock queue

Tests **Prediction 1** (throughput is capped by how long the lock is held,
and the cheap read suffers too) and **Prediction 2** (the backends are
asleep, not busy).

### Baseline

```sh
docker compose run --rm loadgen
```
producing output:
```
t=  5s held= 302 sold_out=   0 no_conn= 280 | hold p50=2.003s  p99=2.24s   | availability p99=2.011s
t= 10s held= 287 sold_out=   0 no_conn= 718 | hold p50=2.004s  p99=2.898s  | availability p99=2.03s
t= 15s held= 292 sold_out=   0 no_conn= 697 | hold p50=2.004s  p99=3.7s    | availability p99=2.016s
t= 20s held= 301 sold_out=   0 no_conn= 703 | hold p50=2.004s  p99=2.831s  | availability p99=2.014s
t= 25s held= 303 sold_out=   0 no_conn= 694 | hold p50=2.004s  p99=3.782s  | availability p99=2.014s
t= 30s held= 318 sold_out=   0 no_conn= 680 | hold p50=2.004s  p99=2.715s  | availability p99=2.014s
t= 35s held= 147 sold_out=   0 no_conn= 265 | hold p50=2.004s  p99=3.819s  | availability p99=2.008s

SLI     holds answered within 300ms: 0.6% of 6000
holds   held=1950 sold_out=0 no_conn=4037 failed=13 (65 holds/s) p50=2.004s p99=3.136s
reads   availability p50=2.004s p99=2.014s
pay     paid=457 rejected_expired=0 failed=1102
audit   sold=1117 of 20000, free=15144, lapsed holds=3739, SOLD TWICE=0
```

This matches Prediction 1:

- **Holds are capped at about 60/s.** That's the steady rate in the 5s
  windows; the summary's 65/s also counts holds that finished after
  arrivals stopped. One transaction at a time at 60/s means each takes
  about 1000 / 60 ≈ 17ms. The pricing call is 10ms of that. The rest is
  queries, round trips, the commit and waking the next buyer.
- **`availability` takes 2s, though it touches no locked row.** It waits for
  a connection behind the holds. Buyers arrive faster than they are served,
  so that line grows until `ACQUIRE_TIMEOUT` (2s) cuts it off. The p50 is
  2s too: this is the normal case, not a slow tail.
- **Most buyers get an error.** 4,037 of 6,000 got a 503, and only 0.6%
  got an answer within 300ms.
- **Payments suffer as well.** 1,102 of 1,559 failed, because they need a
  connection from the same pool. Those buyers had seats and tried to pay,
  so the lock queue also costs sales that were already won.

While it runs, take the four views from "Watching it" in the README.

What Postgres says its connections are doing:
```sh
docker exec lab-postgres psql -U postgres -d labdb -c "
  SELECT state, wait_event_type, wait_event, count(*)
    FROM pg_stat_activity
   WHERE datname = 'labdb' AND pid <> pg_backend_pid()
   GROUP BY 1, 2, 3 ORDER BY 4 DESC"
```
producing output:
```sh
        state        | wait_event_type |  wait_event   | count 
---------------------+-----------------+---------------+-------
 active              | Lock            | transactionid |    15
 active              | Lock            | tuple         |     4
 idle in transaction | Client          | ClientRead    |     1
(3 rows)
```
The single `idle in transaction` row is the important one. It holds the row
locks, and it isn't working: `ClientRead` means Postgres is waiting for the
service to send the next statement, the `UPDATE` that follows the pricing
call. So the 10ms is spent outside the database while the lock is held.

The other 19 are all in the lock queue. `transactionid` means waiting for
the transaction that locked the row to end; `tuple` means waiting in line
behind another waiter for the same row. They show as `active`, but that
only means "in the middle of a query", not "using CPU".

Where the kernel says they sleep. Running:
```sh
docker exec lab-analysis bash -c '
  for p in $(pgrep -f "postgres: postgres labdb"); do cat /proc/$p/wchan; echo; done | sort | uniq -c'
```
produces the output:
```sh
     20 __arm64_sys_epoll_pwait
      2 do_wait
```

All 20 backends are asleep in `epoll_pwait`, which confirms Prediction 2.
(The two `do_wait` entries are most likely the command's own `bash`
processes, whose command line also matches the `pgrep -f` pattern.)

The kernel can't tell the lock holder from the 19 waiters, because Postgres
sleeps the same way for a client and for a row lock. The kernel view rules
out CPU and disk as the bottleneck; `pg_stat_activity` says what the
backends are waiting for.

Lock hand-offs per second:
```sh
docker exec -it lab-analysis bpftrace -e '
  tracepoint:signal:signal_generate /args->sig == 23 && comm == "postgres"/ { @handoffs = count(); }
  interval:s:1 { print(@handoffs); clear(@handoffs); }'
```
produces output:
```sh
Attaching 2 probes...

@handoffs: 199
@handoffs: 200
@handoffs: 187
@handoffs: 214
@handoffs: 181
@handoffs: 206
@handoffs: 207
@handoffs: 212
```

That's about 200 wake-ups/s for about 60 holds/s, so roughly three per
completed hold. The signal counts wake-ups, not finished work. A likely
reason for the extra ones: a woken buyer finds its seats taken, moves to the
next free row, and goes back to sleep behind the next lock.

Increasing the number of connections shouldn't help, since only one
transaction makes progress at a time. We can try this with:
```sh
DB_CONNS=60 docker compose up -d boxoffice
```

Re-running the loadgen produces:
```sh
on sale: 20000 seats, 200 buyers/s for 30s, 20% abandon, 10% pay late, hold TTL 5s

t=  5s held= 325 sold_out=   0 no_conn= 222 | hold p50=2.002s  p99=2.744s  | availability p99=2.024s
t= 10s held= 327 sold_out=   0 no_conn= 676 | hold p50=2.003s  p99=2.878s  | availability p99=2.027s
t= 15s held= 327 sold_out=   0 no_conn= 673 | hold p50=2.003s  p99=10.002s | availability p99=2.01s
t= 20s held= 322 sold_out=   0 no_conn= 675 | hold p50=2.003s  p99=3.106s  | availability p99=2.012s
t= 25s held= 328 sold_out=   0 no_conn= 669 | hold p50=2.003s  p99=3.061s  | availability p99=2.032s
t= 30s held= 339 sold_out=   0 no_conn= 665 | hold p50=2.003s  p99=3.738s  | availability p99=2.035s
t= 35s held= 151 sold_out=   0 no_conn= 259 | hold p50=2.003s  p99=3.656s  | availability p99=2.025s

SLI     holds answered within 300ms: 1.1% of 6000
holds   held=2119 sold_out=0 no_conn=3839 failed=42 (71 holds/s) p50=2.003s p99=4.754s
reads   availability p50=2.002s p99=2.019s
pay     paid=567 rejected_expired=0 failed=1124
audit   sold=1434 of 20000, free=14610, lapsed holds=3956, SOLD TWICE=0
```

and the hand-offs stay the same:
```sh
Attaching 2 probes...

@handoffs: 229
@handoffs: 179
@handoffs: 201
@handoffs: 218
@handoffs: 212
@handoffs: 184
@handoffs: 215
@handoffs: 218
@handoffs: 196
```

Three times the connections moved throughput from 65 to 71 holds/s, a
difference small enough to be noise between single runs. Hand-offs stayed
at about 200/s, and `availability` still takes 2s.

The extra connections only move the waiting from the pool to the lock. At
about 65 holds/s, a hold now keeps its connection for around 60 / 65 ≈ 0.9s,
up from 20 / 60 ≈ 0.3s. The tail got worse: hold p99 went from 3.1s to 4.8s,
and failed requests from 13 to 42.

**Takeaway:** a full pool looks like a reason to add connections. If most of
them are waiting on `Lock` behind one `idle in transaction`, a bigger pool
only makes the queue longer. What helps is holding the lock for less time,
or not waiting for it at all.

The lock wait histogram can be captured like this:
```sh
docker exec -it lab-analysis bash -c '
  BIN=/proc/$(pgrep -o -x postgres)/root/usr/lib/postgresql/16/bin/postgres
  bpftrace -l "usdt:$BIN:postgresql:lock__wait*"    # lists 2 probes if the build has them
  bpftrace -e "
    usdt:$BIN:postgresql:lock__wait__start { @s[tid] = nsecs; }
    usdt:$BIN:postgresql:lock__wait__done /@s[tid]/ {
      @wait_ms = hist((nsecs - @s[tid]) / 1000000); delete(@s[tid]); }"'
```

producing output:
```sh
@wait_ms: 
[0]                   13 |                                                    |
[1]                   16 |                                                    |
[2, 4)                60 |                                                    |
[4, 8)               261 |@@@@                                                |
[8, 16)             3387 |@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@|
[16, 32)             464 |@@@@@@@                                             |
[32, 64)             221 |@@@                                                 |
[64, 128)            179 |@@                                                  |
[128, 256)           140 |@@                                                  |
[256, 512)           110 |@                                                   |
[512, 1K)            157 |@@                                                  |
[1K, 2K)              62 |                                                    |
[2K, 4K)              21 |                                                    |
[4K, 8K)               4 |                                                    |
[8K, 16K)              4 |                                                    |
```

Two thirds of the waits (3,387 of 5,099) last 8-16ms: about one transaction,
pricing call included. That's the signature of a queue moving one
transaction at a time.

The long tail is where buyers really suffer. Only about 5% of waits exceed
512ms, but by a rough estimate from the bucket midpoints they make up most
of the total time spent waiting. A few last over 8s, long enough to run into
the load generator's 10s client timeout. The queue isn't fair: a buyer who
arrives later can start from the seats that are free now, while an earlier
one is still working through rows that are already taken.

These are single waits, not whole requests. One hold can wait several times
as it moves from row to row.

### Fix `pickSeats`

Change only the query in `pickSeats`, so that a buyer never waits for a
seat somebody else is claiming. We do this by adding:
```
LIMIT $2
   FOR UPDATE SKIP LOCKED
``` 

Rebuild and run again:
```sh
docker compose up -d --build boxoffice
docker compose run --rm loadgen
```
producing output:
```sh
on sale: 20000 seats, 200 buyers/s for 30s, 20% abandon, 10% pay late, hold TTL 5s

t=  5s held= 997 sold_out=   0 no_conn=   0 | hold p50=15.6ms  p99=20.5ms  | availability p99=10.3ms
t= 10s held=1000 sold_out=   0 no_conn=   0 | hold p50=15.8ms  p99=20.2ms  | availability p99=9.7ms
t= 15s held=1001 sold_out=   0 no_conn=   0 | hold p50=16ms    p99=20.6ms  | availability p99=8.5ms
t= 20s held=1000 sold_out=   0 no_conn=   0 | hold p50=15.8ms  p99=20ms    | availability p99=9.3ms
t= 25s held=1000 sold_out=   0 no_conn=   0 | hold p50=16.6ms  p99=21.3ms  | availability p99=7.7ms
t= 30s held= 999 sold_out=   0 no_conn=   0 | hold p50=15.7ms  p99=21.8ms  | availability p99=8.3ms
t= 35s held=   3 sold_out=   0 no_conn=   0 | hold p50=16.2ms  p99=17.6ms  | availability p99=5.5ms

SLI     holds answered within 300ms: 100.0% of 6000
holds   held=6000 sold_out=0 no_conn=0 failed=0 (200 holds/s) p50=16ms p99=20.6ms
reads   availability p50=4.9ms p99=8.7ms
pay     paid=4774 rejected_expired=0 failed=0
audit   sold=11811 of 20000, free=5015, lapsed holds=3174, SOLD TWICE=0
```

The lock queue is gone, with the same 20 connections and the same 10ms
pricing call inside the transaction:

| | Before | After |
|---|---|---|
| Holds/s | 65 | 200 |
| Hold p50 / p99 | 2.0s / 3.1s | 16ms / 20.6ms |
| `availability` p99 | 2.0s | 8.7ms |
| Answered within 300ms | 0.6% | 100% |
| 503s (`no_conn`) | 4,037 | 0 |
| Failed payments | 1,102 | 0 |
| Seats sold | 1,117 | 11,811 |

- **The transaction didn't get faster.** A typical hold takes 16ms, close to
  the 17ms per transaction estimated in the baseline. What went away is the
  waiting: transactions now run side by side on different seats.
- **200 holds/s is the arrival rate, not the new limit.** Every buyer got
  seats (about 1,000 per 5s window), so this run doesn't show how much more
  the service could take.
- **`availability` recovered without being touched.** At 200 holds/s and
  about 16ms each, holds keep only 3 or so of the 20 connections busy, so
  other requests no longer wait for one. Payments recovered for the same
  reason.

One problem is still visible in the audit: 3,174 seats are lapsed holds,
which nobody paid for and nobody else can buy. They cost nothing here
because 5,015 seats were still free, but in a venue that sells out they
would be lost sales.
