# Load shedding: say no early, and choose who hears it

Uses the shared lab infrastructure in [tools/](../tools/README.md). The
`analysis` container's `ss` and `bpftrace` show the line of buyers from the
kernel's side. Postgres and the load generator show the rest.

You get a working ticket service that can serve about a fifth of the buyers
who show up. Who gets in is decided in one file,
[boxoffice/admit.go](./boxoffice/admit.go), and it has three problems.
Measure it, fix it, measure again. Plan for 45-75 minutes.

## Service level

- **Hold SLI:** share of *accepted* hold requests answered within 300ms.
  Target: 99%. An honest "sold out" is an answer. Refused buyers are not in
  this number, so always read it next to the share refused.
- **Payment SLI:** share of *all* payment attempts accepted within 300ms.
  Target: 99%. A refused payment counts as a failure.

## Background

When more work arrives than a service can finish, something has to give. If
nothing decides what, a queue does: it grows until a timeout cuts it off,
and then everyone who is served has waited almost that long. The service is
as busy as it can be, and nearly all of its answers are late. The number
that matters is goodput: answers per second that were still in time.

Load shedding turns some requests away at once so the rest are served in
time. It needs three decisions: how many requests run at once, how many may
wait, and who is turned away first. A line adds no throughput under steady
overload. It only absorbs bursts, and everyone in it pays with latency.

Two formulas are enough to size it:

    throughput = slots / time per request
    wait       = requests ahead of you / throughput

The same decisions sit in every connection pool, worker pool, thread pool
and proxy. Often nobody made them, and the default is "wait, for long".

## Hypotheses

Write your numbers down before you run anything.

**Prediction 1 - the line eats the promise.** 1,000 buyers/s arrive. There
are 20 slots, one per connection, and a hold keeps one for a bit more than
90ms. The service will accept about 220 requests/s. With a 2s limit on
waiting, because the line is first come, first served and those who get in 
have waited almost the full 2s; the p50 of an accepted hold will be about 2s, 
and the hold SLI 1% (only the first ~60 initial buyers make it in the whole run).

**Prediction 2 - the database doesn't know.** During that run there will be
about 2400 connections open to the service (Little's law, but not just for hold - 
mind payments and availability as well). Of the 20 Postgres sessions,
none will be waiting for a lock and 20 will be `idle in transaction`.

**Prediction 3 - the line has a longest useful length.** With all 20 slots
busy, the longest line that still keeps an accepted hold under 300ms is
about 60 tops (a bit less in practice). With `MAX_QUEUE=200` the p50 
will be ~1s, and throughput stays the same.

**Prediction 4 - half a fix looks finished.** With a short line that
everyone shares, the hold SLI will be >99%, but the payment SLI 20-25%.
Compared with the broken version it will sell about the same number of seats.

## Setup

```sh
docker compose -f ../tools/analysis/compose.yml up -d --build
docker compose up -d --build
```

- `lab-postgres` - Postgres 16 with default settings. If one from another
  lab is still running, take that one down first.
- `lab-shed-boxoffice` - the service. Knobs: `DB_CONNS` (20, also the number
  of slots), `PRICE_MS` (90, a slow pricing call made inside the hold
  transaction), `MAX_QUEUE` (20, ignored until you use it), `MAX_WAIT` (2s
  in line, then 503), `HOLD_TTL` (5s). It logs a line every 5s.
- `loadgen` - one on-sale per run. Buyers arrive at a constant rate even
  when the service is slow, and latency counts from their due time. A
  refused buyer leaves and doesn't retry. Knobs: `RATE` (1000/s), `BURST`
  (1, how many arrive at the same instant), `SEATS` (20000), `DURATION`
  (30s), `ABANDON` (20%), `SLO` (300ms). Every run resets the seats.

Run one on-sale:
```sh
docker compose run --rm loadgen
RATE=150 docker compose run --rm loadgen     # a day the service can handle
```

After editing `admit.go`, rebuild the service:
```sh
docker compose up -d --build boxoffice
```

To run the reference solution instead of your version:
```sh
ADMIT=_solution/admit.go docker compose up -d --build boxoffice
```

Service knobs are read at start, so pass them to `up`, for example
`MAX_QUEUE=200 docker compose up -d boxoffice`. The next plain `up` goes
back to the defaults.

For editor support outside Docker, run `go mod tidy` here once.

### Watching it

Run these in a second terminal while `loadgen` is running.

What the service says. `waiting` and `avg_wait` are the line:
```sh
docker logs -f lab-shed-boxoffice
```

What each connection is doing, according to Postgres:
```sh
docker exec lab-postgres psql -U postgres -d labdb -c "
  SELECT state, wait_event_type, wait_event, count(*)
    FROM pg_stat_activity
   WHERE datname = 'labdb' AND pid <> pg_backend_pid()
   GROUP BY 1, 2, 3 ORDER BY 4 DESC"
```

How many connections are open to the service, and how many of them have
data the service hasn't read yet:
```sh
PID=$(docker inspect --format '{{.State.Pid}}' lab-shed-boxoffice)
docker exec lab-analysis nsenter --net=/proc/$PID/ns/net \
  ss -tnH state established '( sport = :8080 )' |
  awk '{ n++; if ($1 > 0) unread++ } END { print n+0, "connections,", unread+0, "with unread data" }'
```

How long each request waits for its answer, seen from the kernel: from data
arriving on a socket of port 8080 to the first bytes sent back on it. The
service has no part in this measurement:
```sh
docker exec -it lab-analysis bpftrace -e '
  kprobe:sock_def_readable
    /((struct sock *)arg0)->__sk_common.skc_num == 8080 && !@in[arg0]/ { @in[arg0] = nsecs; }
  kprobe:tcp_sendmsg /@in[arg0]/ {
    @answer_ms = hist((nsecs - @in[arg0]) / 1000000); delete(@in[arg0]); }
  interval:s:10 { exit(); }
  END { clear(@in); }'
```

Memory held by the service:
```sh
docker exec lab-analysis grep VmRSS /proc/$PID/status
```

## Experiments

1. [The line](./experiments/01_the_line.md): Predictions 1 to 3, then limit
   the length of the line.
2. [Who gets in](./experiments/02_who_gets_in.md): Prediction 4, then make
   sure that buyers with seats can pay.

## Tear down

```sh
docker compose --profile load down -v
```
