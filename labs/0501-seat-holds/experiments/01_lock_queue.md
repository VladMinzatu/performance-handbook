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

This tracks closely with the expectation: availability p99 is 2s and the holds are a bit lower than expected, at only 65/s, but the behaviour checks out.

While it runs, take the four views from "Watching it" in the README.

What Postgres says its connections are doing:
```
(paste)
```

Where the kernel says they sleep:
```
(paste)
```

Lock hand-offs per second:
```
(paste)
```

Questions to answer from the output:

- One connection is `idle in transaction`. What is it waiting for, and why
  is it the most important row in the table?
- An idle backend and one stuck behind a lock both sleep in the same kernel
  function. Which of the views tells them apart?
- Would more connections help? Predict, then try
  `DB_CONNS=60 docker compose up -d boxoffice`. Set it back afterwards.

### Fix `pickSeats`

Change only the query in `pickSeats`, so that a buyer never waits for a
seat somebody else is claiming. Rebuild and run again:
```sh
docker compose up -d --build boxoffice
docker compose run --rm loadgen
```
producing output:
```
(paste)
```

> What changed in holds/s, p99, `availability` p99 and hand-offs/s:

### Stretch: shorten the lock instead

Go back to the original query and take the pricing call out of the
picture:
```sh
PRICE_MS=0 docker compose up -d --build boxoffice
RATE=400 docker compose run --rm loadgen
RATE=1000 docker compose run --rm loadgen
```
Has the queue gone, or has its limit moved? What sets the new limit?

> ...
