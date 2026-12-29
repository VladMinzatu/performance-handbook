## Expiry

Tests **Prediction 3** (deadlines that nobody reads lose sales) and
**Prediction 4** (half a fix sells seats twice). Uses a venue small enough
to sell out during the run. Keep your `pickSeats` fix from experiment 1.

### Nobody reads the deadline

```sh
SEATS=2000 docker compose run --rm loadgen
```
producing output:
```
(paste the summary)
```

`lapsed holds` in the audit counts seats that nobody paid for and nobody
else can buy.

> Sold, against your prediction:

### Give lapsed seats back

Change `pickSeats` so a hold past its deadline counts as free. Leave
`confirm` alone for now.
```sh
docker compose up -d --build boxoffice
SEATS=2000 docker compose run --rm loadgen
```
producing output:
```
(paste the summary)
```

Compare the SLI line with the `SOLD TWICE` count.

> Would any latency or error-rate alert have fired?

Which seats were sold twice, and to whom:
```sh
docker exec lab-postgres psql -U postgres -d labdb -c "
  SELECT seat_no, array_agg(hold_id ORDER BY sold_at) AS buyers
    FROM sales GROUP BY seat_no HAVING count(*) > 1 ORDER BY 1 LIMIT 10"
```

### Fix `confirm`

Make `confirm` return `errExpired` unless this hold still owns every one
of its seats. Think through the case where another buyer is reclaiming one
of them at the same moment.
```sh
docker compose up -d --build boxoffice
SEATS=2000 docker compose run --rm loadgen
```
producing output:
```
(paste the summary)
```

You're done when `SOLD TWICE=0`, `rejected_expired` is above zero, and
nearly all 2,000 seats are sold.

> What would you put in place so that a bug here is caught in production?
