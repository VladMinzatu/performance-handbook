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
(paste the last five t= lines and the summary)
```

Holds/s and `availability` p99, against your predictions:

> ...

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
