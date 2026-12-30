## Expiry

Tests **Prediction 3** (deadlines that nobody reads lose sales) and
**Prediction 4** (half a fix sells seats twice). Uses a venue small enough
to sell out during the run. Keeping `pickSeats` fix from experiment 1.

### Nobody reads the deadline

```sh
SEATS=2000 docker compose run --rm loadgen
```
producing output:
```sh
on sale: 2000 seats, 200 buyers/s for 30s, 20% abandon, 10% pay late, hold TTL 5s

t=  5s held= 825 sold_out= 175 no_conn=   0 | hold p50=14.4ms  p99=39.6ms  | availability p99=28.5ms
t= 10s held=   0 sold_out=1000 no_conn=   0 | hold p50=2.2ms   p99=5.4ms   | availability p99=5.5ms
t= 15s held=   0 sold_out=1000 no_conn=   0 | hold p50=2.1ms   p99=5.1ms   | availability p99=5.3ms
t= 20s held=   0 sold_out=1000 no_conn=   0 | hold p50=2ms     p99=4.8ms   | availability p99=5.1ms
t= 25s held=   0 sold_out=1000 no_conn=   0 | hold p50=2.1ms   p99=4.9ms   | availability p99=5.1ms

SLI     holds answered within 300ms: 100.0% of 6000
holds   held=825 sold_out=5175 no_conn=0 failed=0 (28 holds/s) p50=2.2ms p99=17.9ms
reads   availability p50=2.3ms p99=5.1ms
pay     paid=664 rejected_expired=0 failed=0
audit   sold=1603 of 2000, free=0, lapsed holds=397, SOLD TWICE=0
```

This confirms Prediction 3, with 1,603 seats sold. The other 397 are lapsed
holds: about the 20% whose buyers walked away. Late payers still got their
seats (`rejected_expired=0`), because `confirm` doesn't read the deadline
either.

Nothing was held after the first 5s window, and 5,175 buyers were told
"sold out" while those 397 seats sat unpaid. The SLI still reads 100%,
because a fast "sold out" counts as a good answer.

### Give lapsed seats back

Change `pickSeats` so a hold past its deadline counts as free. Leave
`confirm` alone for now.
```sh
docker compose up -d --build boxoffice
SEATS=2000 docker compose run --rm loadgen
```
producing output:
```sh
on sale: 2000 seats, 200 buyers/s for 30s, 20% abandon, 10% pay late, hold TTL 5s

t=  5s held= 801 sold_out= 199 no_conn=   0 | hold p50=15.3ms  p99=21.2ms  | availability p99=9.1ms
t= 10s held= 310 sold_out= 690 no_conn=   0 | hold p50=2.7ms   p99=20.1ms  | availability p99=10.5ms
t= 15s held=  63 sold_out= 937 no_conn=   0 | hold p50=2.1ms   p99=19.2ms  | availability p99=5.3ms
t= 20s held=  16 sold_out= 984 no_conn=   0 | hold p50=1.9ms   p99=18.2ms  | availability p99=5.1ms
t= 25s held=   6 sold_out= 994 no_conn=   0 | hold p50=1.8ms   p99=6.3ms   | availability p99=5.3ms

SLI     holds answered within 300ms: 100.0% of 6000
holds   held=1198 sold_out=4802 no_conn=0 failed=0 (40 holds/s) p50=2.3ms p99=19.4ms
reads   availability p50=2ms p99=5.1ms
pay     paid=963 rejected_expired=0 failed=0
audit   sold=1999 of 2000, free=0, lapsed holds=1, SOLD TWICE=185
```

This confirms Prediction 4: 185 seats sold twice (predicted: 200). Lapsed
seats do go back on sale, with holds continuing in every window and 1,999
seats sold. But about 1 in 11 now has two owners.

No latency or error-rate alert would have fired. The SLI is 100%, no
payment failed, and both buyers of a seat were told their payment worked.

Which seats were sold twice, and to whom:
```sh
docker exec lab-postgres psql -U postgres -d labdb -c "
  SELECT seat_no, array_agg(hold_id ORDER BY sold_at) AS buyers
    FROM sales GROUP BY seat_no HAVING count(*) > 1 ORDER BY 1 LIMIT 10"
```
shows:
```sh
 seat_no |           buyers            
---------+-----------------------------
      49 | {buyer-002019,buyer-001019}
      50 | {buyer-002019,buyer-001019}
      51 | {buyer-002021,buyer-001019}
      52 | {buyer-002021,buyer-001019}
      95 | {buyer-001039,buyer-000037}
      96 | {buyer-001043,buyer-000038}
     109 | {buyer-001045,buyer-000045}
     125 | {buyer-001054,buyer-000053}
     126 | {buyer-001054,buyer-000053}
     127 | {buyer-001054,buyer-000053}
(10 rows)
```

The buyer numbers tell the story. Buyers arrive at 200/s, so 1,000 numbers
apart means 5s apart, which is the hold TTL. In seat 49's case, buyer 1019's
hold ran out, buyer 2019 got the seat right away and paid, and then buyer
1019 paid late. `confirm` accepted both.

### Fix `confirm`

Make `confirm` return `errExpired` unless this hold still owns every one
of its seats. Think through the case where another buyer is reclaiming one
of them at the same moment.
```sh
docker compose up -d --build boxoffice
SEATS=2000 docker compose run --rm loadgen
```
producing output:
```sh
on sale: 2000 seats, 200 buyers/s for 30s, 20% abandon, 10% pay late, hold TTL 5s

t=  5s held= 807 sold_out= 193 no_conn=   0 | hold p50=16.2ms  p99=64.1ms  | availability p99=44.4ms
t= 10s held= 310 sold_out= 690 no_conn=   0 | hold p50=3.1ms   p99=21.8ms  | availability p99=6.9ms
t= 15s held= 106 sold_out= 894 no_conn=   0 | hold p50=2.2ms   p99=22.6ms  | availability p99=22ms
t= 20s held=  33 sold_out= 967 no_conn=   0 | hold p50=2ms     p99=18.7ms  | availability p99=5.4ms
t= 25s held=  13 sold_out= 987 no_conn=   0 | hold p50=1.8ms   p99=16.9ms  | availability p99=5ms

SLI     holds answered within 300ms: 100.0% of 6000
holds   held=1273 sold_out=4727 no_conn=0 failed=0 (42 holds/s) p50=2.3ms p99=22.6ms
reads   availability p50=2.2ms p99=5.5ms
pay     paid=891 rejected_expired=114 failed=0
audit   sold=2000 of 2000, free=0, lapsed holds=0, SOLD TWICE=0
```

Now we have `SOLD TWICE=0`, and all 2,000 seats are sold. The 114 late
payments are rejected, and their seats go to buyers who pay in time.

`confirm` now updates only seats that this hold still owns and whose
deadline hasn't passed, and rolls back unless that covers all of them. If
another buyer is reclaiming a seat at that moment, the `UPDATE` waits for
their transaction, re-checks the row, and no longer matches it.

A rejected buyer has already tried to pay, so a real service would also have
to make sure they aren't charged, or refund them.

> What would you put in place so that a bug here is caught in production?

- **Block it in the database:** `UNIQUE (event_id, seat_no)` on `sales`. A
  second sale of the same seat then fails, whatever the code does.
- **Check correctness directly:** regularly compare sales with distinct
  seats sold, and alert on any difference. The target is zero.
- **Watch payments, not just holds:** alert on the share of payments that
  fail or are rejected. The latency SLI only covers holds, so it would stay
  at 100% even if every payment failed.
- **Watch lapsed holds:** a growing number of unpaid seats past their
  deadline means they aren't going back on sale.

**Takeaway:** an expiry deadline has to be checked in both places: when the
seat is given to someone else, and when the original buyer comes back to
pay. Checking only the first turns lost sales into double sales, and latency
metrics show neither.
