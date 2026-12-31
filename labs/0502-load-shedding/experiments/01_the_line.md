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
```sh
on sale: 20000 seats, 1000 buyers/s in groups of 1 for 30s, 20% abandon, hold TTL 5s

t=  5s holds: accepted=1017 p50=189ms   p99=206ms   refused=3947 in 1ms     | payments: accepted= 62 p99=110ms   refused=451
t= 10s holds: accepted=1026 p50=188ms   p99=203ms   refused=3978 in 1ms     | payments: accepted=139 p99=110ms   refused=660
t= 15s holds: accepted=1024 p50=189ms   p99=202ms   refused=3972 in 1ms     | payments: accepted=118 p99=108ms   refused=676
t= 20s holds: accepted=1023 p50=189ms   p99=202ms   refused=3976 in 1ms     | payments: accepted=142 p99=110ms   refused=701
t= 25s holds: accepted=1029 p50=186ms   p99=199ms   refused=3968 in 900µs   | payments: accepted=114 p99=106ms   refused=713
t= 30s holds: accepted=1032 p50=187ms   p99=200ms   refused=3973 in 900µs   | payments: accepted=110 p99=104ms   refused=736

HOLD SLI     accepted holds answered within 300ms: 100.0% of 6186
PAYMENT SLI  payments accepted within 300ms:       20.5% of 4950
holds        accepted=206/s, in time=206/s, p50=188ms p99=203ms
refused      holds=23814 (79%) after p50=1ms, payments=3937, reads=498, errors=0
audit        sold=2609 of 20000, sold twice=0
```

The same amount of work now arrives in time:

| | No length limit | Line of 20 |
|---|---|---|
| Holds accepted per 5s (steady) | ~1,040 | ~1,025 |
| Holds in time | 2/s | 206/s |
| Hold p50 | 2.1s | 188ms |
| Refused buyers hear "no" after | 2s | 1ms |
| Hold SLI | 0.9% | 100% |
| Payment SLI | 6.5% | 20.5% |
| Seats sold | 3,587 | 2,609 |

The p50 fits the formula: 20 ahead / 210 per second ≈ 95ms in line, plus
about 95ms for the hold. About 79% of buyers are still refused, because a
shorter line doesn't add capacity. They just find out at once.

The hold SLI looks finished, but the last two rows don't. Payments share the
line with 1,000 new buyers/s, and during the rush only about 15% of them get
in. Sales even went down. In the baseline, the leftover line kept accepting
holds for 2s after arrivals stopped, and more buyers got to pay once the
rush was over. That comes from how the test ends, but either way the fix
didn't help sales.

Take the kernel's view again:
```sh
Attaching 4 probes...


@answer_ms: 
[0]                 9447 |@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@|
[1]                   45 |                                                    |
[2, 4)                 1 |                                                    |
[4, 8)                 2 |                                                    |
[8, 16)                0 |                                                    |
[16, 32)               9 |                                                    |
[32, 64)              32 |                                                    |
[64, 128)            347 |@                                                   |
[128, 256)          1911 |@@@@@@@@@@                                          |
```

The answers near 2s are gone. In the baseline everyone waited that long.

> There are two groups in the histogram now. Which is which? Could you tell
> without the service's log?

- **Under 1ms (80%):** refusals. They never reach the database.
- **128-256ms (16%):** accepted holds, line and pricing call included. The
  smaller 64-128ms group is mostly payments and reads that got in: they wait
  in line too, but then take only a few milliseconds.

The timing alone gives most of this away: a hold can't finish in under 90ms,
so the fast group can't be holds that got seats. It can't prove they were
refused, though. A quick "sold out" would look much the same, so you'd need
the status code to be sure. It also shows why latency has to be split by
outcome: the median over all requests here is under 1ms.

### A longer line

```sh
MAX_QUEUE=200 docker compose up -d boxoffice
docker compose run --rm loadgen
```
producing output:
```sh
on sale: 20000 seats, 1000 buyers/s in groups of 1 for 30s, 20% abandon, hold TTL 5s

t=  5s holds: accepted=1000 p50=967ms   p99=1.103s  refused=3807 in 1.1ms   | payments: accepted= 68 p99=1.002s  refused=439
t= 10s holds: accepted=1007 p50=971ms   p99=1.03s   refused=3986 in 1.1ms   | payments: accepted=126 p99=933ms   refused=648
t= 15s holds: accepted=1013 p50=979ms   p99=1.033s  refused=3987 in 1ms     | payments: accepted=111 p99=958ms   refused=694
t= 20s holds: accepted=1035 p50=961ms   p99=998ms   refused=3970 in 1ms     | payments: accepted=124 p99=907ms   refused=719
t= 25s holds: accepted=1024 p50=954ms   p99=993ms   refused=3986 in 1ms     | payments: accepted=136 p99=896ms   refused=694
t= 30s holds: accepted=1022 p50=908ms   p99=984ms   refused=3973 in 1.1ms   | payments: accepted=162 p99=892ms   refused=675

HOLD SLI     accepted holds answered within 300ms: 1.0% of 6291
PAYMENT SLI  payments accepted within 300ms:       6.7% of 5053
holds        accepted=210/s, in time=2/s, p50=960ms p99=1.095s
refused      holds=23709 (79%) after p50=1.1ms, payments=3871, reads=480, errors=0
audit        sold=2931 of 20000, sold twice=0
```

> What did the ten times longer line buy? Work out the p50 from the two
> formulas in the README and compare.

Only waiting. Accepted holds stay the same (210/s against 206/s), but the p50
goes from 188ms to 960ms and the hold SLI from 100% back to 1%. All the slots
were already busy with a line of 20, so a longer one has nothing to add.

Counting holds only, the formula gives 200 / 210 ≈ 0.95s in line plus about
0.1s for the hold: 1.05s. The measured p50 is a bit lower because some places
in the line belong to payments and reads, which are done in milliseconds.
With those included, about 240 requests/s get through, which gives
200 / 240 + 0.1 ≈ 0.93s.

This confirms Prediction 3: the p50 is about 1s and throughput doesn't move.

### No line at all

If a line only adds latency, why have one? This time the service can handle
the average, 150 buyers/s, but they arrive 30 at a time.
```sh
MAX_QUEUE=0 docker compose up -d boxoffice
RATE=150 BURST=30 docker compose run --rm loadgen
```
producing output:
```sh
on sale: 20000 seats, 150 buyers/s in groups of 30 for 30s, 20% abandon, hold TTL 5s

t=  5s holds: accepted= 478 p50=108ms   p99=119ms   refused= 272 in 4.5ms   | payments: accepted=179 p99=17.2ms  refused= 70
t= 10s holds: accepted= 481 p50=107ms   p99=140ms   refused= 269 in 5ms     | payments: accepted=284 p99=24ms    refused=105
t= 15s holds: accepted= 476 p50=108ms   p99=112ms   refused= 274 in 5.4ms   | payments: accepted=279 p99=13ms    refused=120
t= 20s holds: accepted= 478 p50=108ms   p99=115ms   refused= 272 in 5.2ms   | payments: accepted=276 p99=15.2ms  refused= 97
t= 25s holds: accepted= 479 p50=109ms   p99=114ms   refused= 271 in 4.8ms   | payments: accepted=268 p99=12.5ms  refused=102
t= 30s holds: accepted= 479 p50=108ms   p99=116ms   refused= 271 in 4.9ms   | payments: accepted=281 p99=14.5ms  refused= 93

HOLD SLI     accepted holds answered within 300ms: 100.0% of 2871
PAYMENT SLI  payments accepted within 300ms:       74.4% of 2297
holds        accepted=96/s, in time=96/s, p50=108ms p99=119ms
refused      holds=1629 (36%) after p50=4.9ms, payments=587, reads=162, errors=0
audit        sold=4342 of 20000, sold twice=0
```

More than a third of the buyers are refused, although the service can handle
the average. Each group of 30 finds 20 slots, so at least 10 are turned away.
The slots are done after about 100ms and then have almost nothing to do until
the next group arrives 100ms later. The service runs at about half of what it
can do (96 holds/s of about 210) while refusing buyers.

And with the default line of 20:
```sh
docker compose up -d boxoffice
RATE=150 BURST=30 docker compose run --rm loadgen
```
producing output:
```sh
on sale: 20000 seats, 150 buyers/s in groups of 30 for 30s, 20% abandon, hold TTL 5s

t=  5s holds: accepted= 726 p50=114ms   p99=225ms   refused=  14 in 3.8ms   | payments: accepted=333 p99=117ms   refused= 46
t= 10s holds: accepted= 741 p50=114ms   p99=224ms   refused=  12 in 3.2ms   | payments: accepted=503 p99=114ms   refused= 84
t= 15s holds: accepted= 738 p50=115ms   p99=239ms   refused=   9 in 5.6ms   | payments: accepted=497 p99=114ms   refused= 92
t= 20s holds: accepted= 744 p50=114ms   p99=225ms   refused=   7 in 3.9ms   | payments: accepted=509 p99=111ms   refused= 95
t= 25s holds: accepted= 744 p50=112ms   p99=221ms   refused=   8 in 3.7ms   | payments: accepted=502 p99=113ms   refused= 95
t= 30s holds: accepted= 744 p50=114ms   p99=223ms   refused=   4 in 6.6ms   | payments: accepted=512 p99=114ms   refused= 90

HOLD SLI     accepted holds answered within 300ms: 100.0% of 4446
PAYMENT SLI  payments accepted within 300ms:       85.9% of 3566
holds        accepted=148/s, in time=148/s, p50=114ms p99=225ms
refused      holds=54 (1%) after p50=3.9ms, payments=502, reads=61, errors=0
audit        sold=7712 of 20000, sold twice=0
```

The 10 who don't get a slot now wait about 100ms and use the time that was
idle before. The p50 barely changes (114ms against 108ms). The p99 doubles to
225ms, but is still within the promise:

| | No line | Line of 20 |
|---|---|---|
| Holds accepted | 96/s | 148/s |
| Holds refused | 36% | 1% |
| Hold p50 / p99 | 108ms / 119ms | 114ms / 225ms |
| Payment SLI | 74.4% | 85.9% |
| Seats sold | 4,342 | 7,712 |

Payments still miss their 99% target, even though the service isn't
overloaded on average. They can arrive just after a group has filled the
slots and part of the line.

> What is the line for, then? How would you pick its length for a service
> you don't know yet?

A line is for bursts. It carries work from a busy moment to a quiet one that
follows soon after. Under steady overload the quiet moment never comes, so
the line only adds latency.

To pick its length, measure two things under full load: throughput and the
time per request. Then:

    longest line = throughput * (promised latency - time per request)

Here that's 210/s * (300ms - 95ms) ≈ 43. Treat it as a ceiling and stay below
it, since requests sometimes take longer. Then check that it covers a normal
burst: a group of 30 needs 10 places, plus some for payments and reads, so 20
is a reasonable choice. If a normal burst needs more than the ceiling, the
answer is more capacity, not a longer line.

A length limit assumes the service keeps its speed. If each request suddenly
takes longer, the same line means a longer wait, so a time limit is still
needed. At 2s, `MAX_WAIT` is too long to protect a 300ms promise; about 200ms
would fit it.

**Takeaway:** the length of the line decides how long people wait, not how
many are served. Size it from the latency you promised, and refuse the rest
at once.
