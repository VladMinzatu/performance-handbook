## Who gets in

Tests **Prediction 4** (a short line that everyone shares looks finished).
Uses your version from experiment 1, with `MAX_QUEUE` back at 20.

### Look past the hold SLI

Take the baseline and your fixed run at `RATE=1000` from experiment 1, and
fill this in from their summaries:

| | Baseline | Short line, shared |
|---|---|---|
| Hold SLI | 0.9% | 100.0% |
| Payment SLI | 6.5% | 20.5% |
| Payments refused | 3,865 of 5,313 (73%) | 3,937 of 4,950 (80%) |
| Seats sold | 3,587 | 2,609 |

> Which of the two would you rather have in production? Which would your
> dashboard say is healthy?

The short line, because buyers get an answer quickly either way. But a
dashboard with only the hold SLI would call it healthy at 100%, while 4 in 5
payments fail and it sells no more seats than the baseline.

> What share of all requests is refused, and what share of payments? Why
> are they so close?

With the short line, 79% of all requests and 80% of payments (baseline: 77%
and 73%). They're close because `enter` ignores what a request wants, so a
payment has roughly the same odds as everyone else.

> What has a buyer who reaches the payment step already cost you? What does
> refusing them throw away?

About 95ms of a slot, the scarcest thing here, and seats that nobody else can
buy until the hold expires. Refusing them throws away that work and a nearly
certain sale, to save a payment that takes only a few milliseconds.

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
```sh
on sale: 20000 seats, 1000 buyers/s in groups of 1 for 30s, 20% abandon, hold TTL 5s

t=  5s holds: accepted= 920 p50=197ms   p99=274ms   refused=4042 in 1ms     | payments: accepted=448 p99=10.2ms  refused=  0
t= 10s holds: accepted= 941 p50=198ms   p99=240ms   refused=4059 in 900µs   | payments: accepted=736 p99=9.8ms   refused=  0
t= 15s holds: accepted= 942 p50=198ms   p99=238ms   refused=4059 in 900µs   | payments: accepted=751 p99=9.5ms   refused=  0
t= 20s holds: accepted= 945 p50=199ms   p99=228ms   refused=4054 in 900µs   | payments: accepted=776 p99=10.4ms  refused=  0
t= 25s holds: accepted= 946 p50=199ms   p99=223ms   refused=4055 in 900µs   | payments: accepted=780 p99=10.7ms  refused=  0
t= 30s holds: accepted= 948 p50=199ms   p99=213ms   refused=4050 in 800µs   | payments: accepted=754 p99=8.7ms   refused=  0

HOLD SLI     accepted holds answered within 300ms: 100.0% of 5680
PAYMENT SLI  payments accepted within 300ms:       100.0% of 4536
holds        accepted=189/s, in time=189/s, p50=198ms p99=248ms
refused      holds=24320 (81%) after p50=900µs, payments=0, reads=0, errors=0
audit        sold=11382 of 20000, sold twice=0
```

You're done when both SLIs are above 99% at `RATE=1000`.

Both are at 100%. Payments and reads now have 2 of the 20 slots to
themselves, so new buyers can't keep them out: none was refused, and the
payment p99 is about 10ms. That's enough, because about 150 payments/s at
around 5ms each need less than one slot. Most new buyers (81%) are still
refused, but now it's the right group that hears "no".

> How many more seats did you sell, with the same database and the same
> number of connections?

8,773 more: 11,382 against 2,609 with the shared line, or 4.4 times as many.
Nothing got faster. The holds that were already being made now end in a sale.

> Your holds now have fewer slots. What did that cost in holds per second?

17 holds/s: 189/s against 206/s, or 8%. The p50 went from 188ms to 198ms,
because the line moves a little slower.

### When the line was sized for another day

The pricing service gets slower:
```sh
PRICE_MS=400 docker compose up -d boxoffice
docker compose run --rm loadgen
```
producing output:
```sh
on sale: 20000 seats, 1000 buyers/s in groups of 1 for 30s, 20% abandon, hold TTL 5s

t=  5s holds: accepted= 216 p50=813ms   p99=1.205s  refused=4745 in 1ms     | payments: accepted= 96 p99=8.4ms   refused=  0
t= 10s holds: accepted= 216 p50=816ms   p99=1.201s  refused=4785 in 1ms     | payments: accepted=179 p99=7.4ms   refused=  0
t= 15s holds: accepted= 216 p50=813ms   p99=1.189s  refused=4784 in 1ms     | payments: accepted=176 p99=7.6ms   refused=  0
t= 20s holds: accepted= 234 p50=813ms   p99=1.195s  refused=4764 in 1ms     | payments: accepted=174 p99=8ms     refused=  0
t= 25s holds: accepted= 216 p50=816ms   p99=1.2s    refused=4784 in 1ms     | payments: accepted=175 p99=8.6ms   refused=  0
t= 30s holds: accepted= 216 p50=814ms   p99=1.196s  refused=4785 in 1ms     | payments: accepted=174 p99=35.8ms  refused=  0

HOLD SLI     accepted holds answered within 300ms: 0.0% of 1352
PAYMENT SLI  payments accepted within 300ms:       100.0% of 1054
holds        accepted=45/s, in time=0/s, p50=814ms p99=1.2s
refused      holds=28648 (95%) after p50=1ms, payments=0, reads=0, errors=0
audit        sold=2604 of 20000, sold twice=0
```

> Which SLI survives, and why? The other one can't be saved by any line
> length. What would you alert on, and what could the service do about it?

The payment SLI survives at 100%: payments don't call the pricing service,
and their slots can't be taken by slow holds. The hold SLI drops to 0%,
because the pricing call alone takes 400ms, so even with no line every hold
is late. The line makes it worse: it was sized for 210 holds/s, and at 45/s
the same 20 places add over 400ms.

**Alert on** both SLIs, the share of buyers refused (95% here), and the
duration of the pricing call, which points to the cause.

**The service could** put a timeout on the pricing call and fall back to a
cached or default price, which would save the hold SLI. Moving the call out
of the transaction would also stop it from occupying a slot, so throughput
would recover, but a buyer who has to wait for the price would still be late.

**Takeaway:** when you can't serve everyone, choose who is refused. Reserve
capacity for the requests that finish work you've already paid for, and
measure them separately, because the SLI for new requests won't show that
they're failing.

Put the default back with `docker compose up -d boxoffice`.
