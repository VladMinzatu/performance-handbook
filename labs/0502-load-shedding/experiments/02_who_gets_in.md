## Who gets in

Tests **Prediction 4** (a short line that everyone shares looks finished).
Uses your version from experiment 1, with `MAX_QUEUE` back at 20.

### Look past the hold SLI

Take the baseline and your fixed run at `RATE=1000` from experiment 1, and
fill this in from their summaries:

| | Baseline | Short line, shared |
|---|---|---|
| Hold SLI | | |
| Payment SLI | | |
| Payments refused | | |
| Seats sold | | |

> Which of the two would you rather have in production? Which would your
> dashboard say is healthy?

> What share of all requests is refused, and what share of payments? Why
> are they so close?

> What has a buyer who reaches the payment step already cost you? What does
> refusing them throw away?

### Let buyers with seats pay

Fix problem 3. `enter` knows what each request wants: `kindHold`, `kindPay`
or `kindRead`. Make sure that a wave of new buyers can't keep a payment from
getting a slot. Work out how many slots payments need: arrivals per second
times the few ms that each one takes.
```sh
docker compose up -d --build boxoffice
docker compose run --rm loadgen
```
producing output:
```

```

You're done when both SLIs are above 99% at `RATE=1000`.

> How many more seats did you sell, with the same database and the same
> number of connections?

> Your holds now have fewer slots. What did that cost in holds per second?

### When the line was sized for another day

The pricing service gets slower:
```sh
PRICE_MS=400 docker compose up -d boxoffice
docker compose run --rm loadgen
```
producing output:
```

```

> Which SLI survives, and why? The other one can't be saved by any line
> length. What would you alert on, and what could the service do about it?

Put the default back with `docker compose up -d boxoffice`.
