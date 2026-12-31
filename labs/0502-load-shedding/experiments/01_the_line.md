## The line

Tests **Prediction 1** (without a length limit, everyone served is late),
**Prediction 2** (the database can't see the line) and **Prediction 3** (how
long the line may be).

### Baseline

```sh
docker compose run --rm loadgen
```
producing output:
```sh
on sale: 20000 seats, 1000 buyers/s in groups of 1 for 30s, 20% abandon, hold TTL 5s

t=  5s holds: accepted=1027 p50=1.984s  p99=2.101s  refused=1951 in 2.002s  | payments: accepted= 34 p99=2.006s  refused=177
t= 10s holds: accepted=1033 p50=2.095s  p99=2.106s  refused=3967 in 2.002s  | payments: accepted=158 p99=2.015s  refused=667
t= 15s holds: accepted=1040 p50=2.095s  p99=2.101s  refused=3962 in 2.002s  | payments: accepted=125 p99=2.006s  refused=700
t= 20s holds: accepted=1040 p50=2.095s  p99=2.102s  refused=3960 in 2.002s  | payments: accepted=143 p99=2.008s  refused=710
t= 25s holds: accepted=1020 p50=2.095s  p99=2.109s  refused=3980 in 2.002s  | payments: accepted=155 p99=2.015s  refused=660
t= 30s holds: accepted=1041 p50=2.094s  p99=2.101s  refused=3960 in 2.002s  | payments: accepted=146 p99=2.007s  refused=662
t= 35s holds: accepted= 439 p50=2.095s  p99=2.1s    refused=1580 in 2.002s  | payments: accepted=686 p99=2.004s  refused=289

HOLD SLI     accepted holds answered within 300ms: 0.9% of 6640
PAYMENT SLI  payments accepted within 300ms:       6.5% of 5313
holds        accepted=221/s, in time=2/s, p50=2.095s p99=2.105s
refused      holds=23360 (78%) after p50=2.002s, payments=3865, reads=500, errors=0
audit        sold=3587 of 20000, sold twice=0

```

This matches Prediction 1. About 208 holds/s are accepted in the steady 5s
windows (the summary's 221/s includes the line being served after arrivals
stop), and the p50 is 2.1s: 2s in line plus the hold itself. Only 0.9% were
in time, about 60 buyers in the whole run.

Being refused is slow too. 78% of the buyers waited 2s to hear "no".

While it runs, take the views from "Watching it" in the README.

What the service says:
```sh
2026/12/31 13:29:34 boxoffice up: db_conns=20 max_queue=20 max_wait=2s price=90ms hold_ttl=5s
2026/12/31 13:29:39 hold in=200 refused=0 | pay in=0 refused=0 | read in=4 refused=0 | errors=0 | running=20 waiting=718 avg_wait=331.6ms avg_in_db=92.1ms
2026/12/31 13:29:44 hold in=1040 refused=2660 | pay in=62 refused=287 | read in=18 refused=56 | errors=0 | running=20 waiting=2373 avg_wait=1.8004s avg_in_db=89.3ms
2026/12/31 13:29:49 hold in=1020 refused=3984 | pay in=143 refused=691 | read in=14 refused=87 | errors=0 | running=20 waiting=2355 avg_wait=1.997s avg_in_db=84.5ms
2026/12/31 13:29:54 hold in=1040 refused=3956 | pay in=132 refused=721 | read in=17 refused=82 | errors=0 | running=20 waiting=2346 avg_wait=1.9982s avg_in_db=84.4ms
2026/12/31 13:29:59 hold in=1040 refused=3957 | pay in=148 refused=663 | read in=16 refused=84 | errors=0 | running=20 waiting=2379 avg_wait=1.9982s avg_in_db=83.1ms
2026/12/31 13:30:04 hold in=1036 refused=3968 | pay in=151 refused=683 | read in=14 refused=86 | errors=0 | running=20 waiting=2358 avg_wait=1.9973s avg_in_db=83.4ms
2026/12/31 13:30:09 hold in=1043 refused=3957 | pay in=154 refused=665 | read in=15 refused=86 | errors=0 | running=20 waiting=1452 avg_wait=1.9984s avg_in_db=82.3ms
```

`running=20` and `waiting` at about 2,370 show a service that is full with a
long line. `avg_wait` settles just under the 2s limit: slots go to whoever
has waited longest, so those who get in were about to time out. Payments
wait in the same line, and most are refused as well.

What Postgres says its connections are doing:
```sh
docker exec lab-postgres psql -U postgres -d labdb -c "
  SELECT state, wait_event_type, wait_event, count(*)
    FROM pg_stat_activity
   WHERE datname = 'labdb' AND pid <> pg_backend_pid()
   GROUP BY 1, 2, 3 ORDER BY 4 DESC"
```
produces output:
```sh
        state        | wait_event_type | wait_event | count 
---------------------+-----------------+------------+-------
 idle in transaction | Client          | ClientRead |    20
(1 row)
```

No session waits for a lock. All 20 have a transaction open and wait for the
service's next statement while it makes the pricing call.

Connections open to the service, and its memory:
```sh
PID=$(docker inspect --format '{{.State.Pid}}' lab-shed-boxoffice)
docker exec lab-analysis nsenter --net=/proc/$PID/ns/net \
  ss -tnH state established '( sport = :8080 )' |
  awk '{ n++; if ($1 > 0) unread++ } END { print n+0, "connections,", unread+0, "with unread data" }'
```
producing output:
```sh
2409 connections, 1 with unread data
```

This matches Little's law: about 1,190 requests/s (holds, payments and
reads) that each stay about 2s is about 2,400 connections. Almost none have
unread data, because the service reads each request right away and then makes
it wait. The line is inside the process, so socket queues look healthy.

How long requests wait, from the kernel:
```sh
docker exec -it lab-analysis bpftrace -e '
  kprobe:sock_def_readable
    /((struct sock *)arg0)->__sk_common.skc_num == 8080 && !@in[arg0]/ { @in[arg0] = nsecs; }
  kprobe:tcp_sendmsg /@in[arg0]/ {
    @answer_ms = hist((nsecs - @in[arg0]) / 1000000); delete(@in[arg0]); }
  interval:s:10 { exit(); }
  END { clear(@in); }'
```
producing output:
```sh
Attaching 4 probes...

@answer_ms: 
[1K, 2K)            7834 |@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@|
[2K, 4K)            1652 |@@@@@@@@@@                                          |
```

Nobody got an answer in under a second, not even a refusal. `K` is 1,024
here, so the buckets split at 2,048ms, which happens to separate two groups:

- **Below:** mostly refusals, sent at about 2.0s, plus the few payments and
  reads that got in and finished within milliseconds.
- **Above:** accepted holds, at about 2.1s. 1,652 of them fits 208/s over
  the 8s or so in which this 10s capture could see complete requests.

> Compare "accepted" and "in time" in the summary. What is the service
> doing with the difference?

221/s were accepted and 2/s were in time. The other 219/s got the full
amount of work, but the answer came too late. The service is as busy as it
can be, and its goodput is close to zero.

> Someone looks only at Postgres and says "the database is fine, it isn't
> even waiting for locks". Are they right? What are they missing?

They're right that the database is healthy. They're missing the 2,400
requests in the service, of which Postgres only ever sees 20. The one hint
is that all 20 sessions are `idle in transaction`: every connection is
taken, and what they wait for is outside the database.

> Would `DB_CONNS=60` fix this run? What would it cost? (Try it if you like.)

It would help, but not fix it. `DB_CONNS` also sets the number of admission
slots, and holds don't block each other here, so three times the slots should
accept about three times the holds: around 620/s. That's still below the
1,000/s arriving, so the line would grow to the 2s limit again and accepted
holds would stay late, at least until the seats run out.

Keeping up with 1,000/s would take about 100 slots, which is all of
Postgres's default `max_connections` (100). Each one is a server process with
its own memory, and the pricing service would get five times as many calls at
once. More slots raise the limit; they don't decide what happens when a more
popular sale goes past it.

### Limit the length of the line

Fix problems 1 and 2 in `enter`: a request takes a free slot, or joins the
line if there is room, or is refused at once. Leave problem 3 for now. Think
through what happens when 500 requests check for room at the same instant.
```sh
docker compose up -d --build boxoffice
docker compose run --rm loadgen
```
producing output:
```

```

Take the kernel's view again:
```

```

> There are two groups in the histogram now. Which is which? Could you tell
> without the service's log?

### A longer line

```sh
MAX_QUEUE=200 docker compose up -d boxoffice
docker compose run --rm loadgen
```
producing output:
```

```

> What did the ten times longer line buy? Work out the p50 from the two
> formulas in the README and compare.

### No line at all

If a line only adds latency, why have one? This time the service can handle
the average, 150 buyers/s, but they arrive 30 at a time.
```sh
MAX_QUEUE=0 docker compose up -d boxoffice
RATE=150 BURST=30 docker compose run --rm loadgen
```
producing output:
```

```

And with the default line of 20:
```sh
docker compose up -d boxoffice
RATE=150 BURST=30 docker compose run --rm loadgen
```
producing output:
```

```

> What is the line for, then? How would you pick its length for a service
> you don't know yet?
