# Seat holds: a queue you didn't mean to build, and a hold that must give up its seat

Uses the shared lab infrastructure in [tools/](../tools/README.md). The
`analysis` container's `bpftrace` shows the lock queue from the kernel's
side. Postgres and the load generator show the rest.

You get a working ticket service with three problems in one file,
[boxoffice/claim.go](./boxoffice/claim.go). Measure it, fix it, measure
again. Plan for 45-75 minutes.

## Service level

- **Latency SLI:** share of hold requests answered within 300ms. An honest
  "sold out" is an answer. A 503 isn't. Target: 99%.
- **Correctness:** no seat is ever sold twice. Target: zero, no error budget.

## Background

A buyer picks "best available", gets the seats on hold while they pay, and
loses them if they don't pay in time. In Postgres a hold is a state on the
seat's row plus a deadline.

"Best available" sends every buyer to the same rows: the front of the
house. `SELECT ... ORDER BY seat_no LIMIT n FOR UPDATE` makes the second
buyer wait for the first one's transaction, only to find those seats
taken, move on, and meet the next buyer's lock. One transaction makes
progress at a time, so throughput is capped near 1 / (time the lock is
held), however many connections or cores there are.

The waiting transactions each hold a pooled connection. Once they hold
all of them, requests that never touch a contested row wait too.

The same shape appears wherever many workers claim the next item from one
table: job queues, outbox relays, coupon codes, inventory reservations.

## Hypotheses

Write your numbers down before you run anything.

**Prediction 1 - the lock queue caps throughput.** 200 buyers/s arrive,
the pool has 20 connections, and the transaction includes a 10ms pricing
call. The baseline will complete about 85 holds/s (tops 100/s, if the lock 
were held for exactly 10ms, but it's held until the transaction commits, so
add some round trips and an fsync). The `availability`
endpoint, a cheap read on the same pool, will have a p99 of about 2s. (
because the pool queue grows until the acquire timeout caps it.")

**Prediction 2 - it doesn't look like overload from the kernel.** During
that run, the Postgres backends will spend most of their time
asleep. (about 19 of the 20 backends are waiting for a lock at any moment).

**Prediction 3 - unread deadlines lose sales.** With 2,000 seats, 20% of
buyers walking away and 10% paying too late, a service with a fixed lock
queue but unread deadlines will end up selling about about 1,600 seats; 
the 20% held by buyers who walk away are never released, while late payers
actually still get theirs.

**Prediction 4 - fixing only half of expiry is worse than not fixing it.**
If expired holds are given to new buyers but `confirm` stays as it is,
____ seats will be sold twice, and the latency SLI will read ____%.

## Setup

```sh
docker compose -f ../tools/analysis/compose.yml up -d --build
docker compose up -d --build
```

- `lab-postgres` - Postgres 16 with default settings.
- `lab-seats-boxoffice` - the service. Knobs: `DB_CONNS` (20), `HOLD_TTL`
  (5s, so expiry happens while you watch), `PRICE_MS` (10, a pricing call
  made inside the hold transaction), `ACQUIRE_TIMEOUT` (2s wait for a
  connection, then 503). It logs a line every 5s.
- `loadgen` - one on-sale per run. Buyers arrive at a constant rate even
  when the service is slow, and latency counts from their due time. Knobs:
  `RATE` (200/s), `SEATS` (20000), `DURATION` (30s), `ABANDON` (20%),
  `LATE` (10%), `SLO` (300ms). Every run resets the seats, then ends with
  an audit of what was sold.

Run one on-sale:
```sh
docker compose run --rm loadgen
SEATS=2000 docker compose run --rm loadgen    # a small venue that sells out
```

After editing `claim.go`, rebuild the service:
```sh
docker compose up -d --build boxoffice
```

To run the reference solution instead of your version:
```sh
CLAIM=_solution/claim.go docker compose up -d --build boxoffice
```

Service knobs are read at start, so pass them to `up`, for example
`PRICE_MS=0 docker compose up -d boxoffice`. `HOLD_TTL` is used by both
containers: `export` it if you change it.

For editor support outside Docker, run `go mod tidy` here once.

### Watching it

Run these in a second terminal while `loadgen` is running.

What each connection is doing, according to Postgres:
```sh
docker exec lab-postgres psql -U postgres -d labdb -c "
  SELECT state, wait_event_type, wait_event, count(*)
    FROM pg_stat_activity
   WHERE datname = 'labdb' AND pid <> pg_backend_pid()
   GROUP BY 1, 2, 3 ORDER BY 4 DESC"
```

Where the backends sleep, according to the kernel:
```sh
docker exec lab-analysis bash -c '
  for p in $(pgrep -f "postgres: postgres labdb"); do cat /proc/$p/wchan; echo; done | sort | uniq -c'
```

Lock hand-offs per second. A Postgres backend that gives up a lock wakes
the next one with `SIGURG` (signal 23), so signals sent by `postgres`
count the hand-offs:
```sh
docker exec -it lab-analysis bpftrace -e '
  tracepoint:signal:signal_generate /args->sig == 23 && comm == "postgres"/ { @handoffs = count(); }
  interval:s:1 { print(@handoffs); clear(@handoffs); }'
```

How long each lock wait lasts, from Postgres's own USDT probes:
```sh
docker exec -it lab-analysis bash -c '
  BIN=/proc/$(pgrep -o -x postgres)/root/usr/lib/postgresql/16/bin/postgres
  bpftrace -l "usdt:$BIN:postgresql:lock__wait*"    # lists 2 probes if the build has them
  bpftrace -e "
    usdt:$BIN:postgresql:lock__wait__start { @s[tid] = nsecs; }
    usdt:$BIN:postgresql:lock__wait__done /@s[tid]/ {
      @wait_ms = hist((nsecs - @s[tid]) / 1000000); delete(@s[tid]); }"'
```

## Experiments

1. [The lock queue](./experiments/01_lock_queue.md): Predictions 1 and 2,
   then fix `pickSeats`.
2. [Expiry](./experiments/02_expiry.md): Predictions 3 and 4, then fix
   expiry and `confirm`.

## Tear down

```sh
docker compose --profile load down -v
```
