## The line

Tests **Prediction 1** (without a length limit, everyone served is late),
**Prediction 2** (the database can't see the line) and **Prediction 3** (how
long the line may be).

### Baseline

```sh
docker compose run --rm loadgen
```
producing output:
```

```

While it runs, take the views from "Watching it" in the README.

What the service says:
```

```

What Postgres says its connections are doing:
```

```

Connections open to the service, and its memory:
```

```

How long requests wait, from the kernel:
```

```

> Compare "accepted" and "in time" in the summary. What is the service
> doing with the difference?

> Someone looks only at Postgres and says "the database is fine, it isn't
> even waiting for locks". Are they right? What are they missing?

> Would `DB_CONNS=60` fix this run? What would it cost? (Try it if you like.)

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
