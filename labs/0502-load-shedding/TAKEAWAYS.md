# Takeaways: queues, capacity and contention

General rules for any system where requests share something limited:
connections, workers, locks, a slow dependency. The examples use made-up
numbers. The formulas give estimates to check against a measurement, not
exact answers.

## The formulas

| Question | Formula |
|---|---|
| How much can it serve? | `throughput = slots / time per request` |
| How many requests are inside? | `in flight = arrival rate * time each one stays` |
| How long will I wait? | `wait = requests ahead / throughput` |
| How long may the line be? | `longest line = throughput * (promised latency - time per request)` |
| How many slots does this traffic need? | `slots = arrival rate * time per request` |

The examples below use one service: **8 workers, 40ms per request, and a
promise to answer within 250ms**.

## 1. Find the limit first

`throughput = slots / time per request`: 8 / 0.040s = **200/s**.

- "Time per request" is how long the slot is *occupied*, including time spent
  waiting for something else. A worker that sleeps 35ms on a remote call is
  as unavailable as one that computes for 35ms.
- There are only two ways to raise the limit: more slots, or less time per
  slot. A longer queue does neither.
- **A shared lock is a resource with one slot.** If every request holds the
  same lock for 10ms, the limit is 100/s, whatever the number of workers.
- The smallest limit wins. With 8 workers (200/s) and that lock (100/s), the
  system does 100/s, and adding workers only adds waiters.

## 2. Little's law: count what's inside

`in flight = arrival rate * time each one stays`

It holds for any stable system, whatever happens inside, as long as you
average over a long enough period. Know two of the values and you get the
third:

- **Size a pool:** 300 requests/s that each use a connection for 20ms keep
  300 * 0.020 = 6 connections busy. Add room for bursts.
- **Find the hidden time:** 500 requests in flight at 1,000/s means each stays
  0.5s. If the work takes 40ms, the other 460ms is waiting.
- **Predict open connections:** 1,000/s arriving at a service where everyone
  waits up to a 2s timeout means about 2,000 open requests.

Two easy mistakes:

- **Leaving out some of the traffic.** Refused requests, cheap reads and
  health checks count too, for as long as they stay.
- **Using it before things are steady.** If more arrives than leaves, the
  number inside is still growing and there is no steady answer yet.

## 3. What a queue does under overload

If 300/s arrive and 200/s are served, the line grows by 100 every second.
After 10s it holds 1,000 requests, and a new one waits 1,000 / 200 = 5s.
Nothing stabilises this except a limit.

If the only limit is a timeout, the line grows until the timeout applies. In
a first come, first served line, whoever reaches the front has then waited
almost the whole timeout. So **the timeout becomes the normal latency**, for
the median as well as the tail. A p50 that sits just at a configured timeout
is a strong sign of this.

The system is fully busy, but nearly every answer is late. The number to
watch is **goodput**: answers per second that were still useful.

Trouble starts before 100%. With random arrivals and a single slot, a common
approximation is `time in system = time per request / (1 - utilisation)`:
twice the time at 50% busy, 5 times at 80%, 10 times at 90%. Several slots
sharing a line soften this, but the shape is the same.

## 4. Sizing a queue

**A queue is for bursts.** It moves work from a busy moment to a quiet one
soon after. Under steady overload the quiet moment never comes, so the queue
adds latency and no throughput.

1. **Ceiling, from the promise:** 200/s * (250ms - 40ms) = **42 places**.
   Anyone further back is already late when they join.
2. **Need, from the burst:** 40 requests arrive together and 8 start at once,
   so 32 have to wait. 32 < 42, so it fits.
3. **Recovery:** the burst takes 40 / 200 = 0.2s to clear. If the next one
   comes sooner than that, the lines add up and it's an overload.
4. **Pick a value between need and ceiling**, with some margin below the
   ceiling because requests sometimes take longer.

If the need is larger than the ceiling, no queue length works. You need more
capacity, faster requests or a looser promise.

| Situation | Queue |
|---|---|
| Bursts, but average load is below the limit | Short, sized as above |
| Steady overload | Short; refuse the rest at once |
| Nobody waits for the answer (emails, reports) | Can be long; watch the age of the oldest item |
| Time per request alone is over the promise | No length helps; fix the time |

**Limit both length and time.** A length limit assumes a certain speed. If
requests take 400ms instead of 40ms, the same 42 places mean 2.1s of waiting
instead of 0.21s. A time limit near the waiting budget (here 250 - 40 = 210ms)
covers that case.

Queues are often there by default: connection pools, thread pools, proxies,
accept backlogs. Check what limits each has. Often it's "none" or "30s".

## 5. Refuse early, and choose whom

When more arrives than you can serve, some requests will fail. You only
decide which ones and how quickly.

- **Refuse at once.** A "no" in 1ms is better for everyone than a "no" after
  2s: the client can react, and nothing is held open.
- **Refuse new work before nearly finished work.** Late steps, such as paying
  or saving, are often cheap and carry the value of everything done before.
  If all steps share one line, they're refused as often as new arrivals.
- **Reserve slots for what matters.** If 100 checkouts/s take 10ms each, they
  need 100 * 0.010 = 1 slot. Reserving 2 of 20 costs new work about 10% of its
  capacity. The price is that reserved slots sit idle when not needed.
- **Expect retries.** Refused clients often come back, which adds load at the
  worst moment. Retries need a growing, randomised delay and a limit.

The same separation protects against a slow dependency: requests that don't
use it keep working if they don't share slots with those that do.

## 6. Lines behind a lock

Many workers claiming "the next item" from one table all want the same row,
so they line up behind its lock. It looks parallel but runs one at a time.
In order of preference:

1. **Don't wait for it.** If any item will do, skip locked ones
   (`FOR UPDATE SKIP LOCKED`). This gives up strict ordering, and "nothing
   left" may be slightly early. It's wrong where every row counts, such as
   adding up a balance.
2. **Hold it for less time.** Keep network calls out of the transaction. A
   30ms call inside a lock limits the whole system to about 33/s.
3. **Split it.** Several counters or partitions instead of one.

A bigger connection pool isn't on this list. It moves the waiting from the
pool to the lock. Waiters also hold connections, so requests that never touch
the lock end up waiting too.

## 7. Leases and expiry

Anything lent out for a limited time (a reservation, a job claim, a
distributed lock) has a deadline that must be checked in **two** places:

- **When giving it to someone else.** Otherwise abandoned items are lost.
- **When the first owner comes back.** Otherwise two owners both succeed.

Doing only the first is worse than doing neither: it turns lost items into
double use. For the second, check and change in one atomic step, then look at
how many rows changed:

```sql
UPDATE jobs SET state = 'done'
 WHERE id = $1 AND state = 'claimed' AND owner = $2 AND lease_until > now();
-- 0 rows changed: you no longer own it
```

Judge the deadline by one clock, usually the database's. Add a constraint
(such as `UNIQUE`) as a last line of defence that doesn't depend on the code
being right.

## 8. Recognising it

| What you see | Likely meaning |
|---|---|
| Latency high, CPU and disk quiet | Requests are waiting, not working |
| p50 close to a configured timeout | An overloaded queue without a useful length limit |
| Pool full, sessions waiting on `Lock` | A lock queue; more connections won't help |
| Pool full, sessions `idle in transaction` | The application is holding transactions open while doing something else |
| Database healthy, service slow | The line is inside the service, before the database |
| Very fast responses, few successes | Mostly refusals; perhaps something is stuck |

A sleeping process looks the same to the kernel whatever it waits for. Use
the kernel to rule out CPU and disk, and the application or database to learn
the reason.

## 9. Measuring it honestly

- **Keep arrivals independent of the service.** If the load generator waits
  for an answer before sending the next request, a slow service slows the
  test down and hides its own queue. Count latency from when the request was
  *due*.
- **Split latency by outcome.** Fast refusals pull the median down. Always
  show the share refused next to the latency of accepted requests.
- **Give each important step its own SLI.** A healthy number for the first
  step says nothing about the last one.
- **Check correctness directly.** Selling something twice is fast and returns
  200. Only a check on the data finds it.
- **Mind the edges of a test.** Queues fill at the start and drain at the end.
  Compare the steady middle, or totals can mislead.
- **Know whether you measured the limit.** If everything that arrived was
  served, you measured the arrival rate, not the capacity.

## Before you run anything

1. How many slots, and how long is each one occupied? That's the limit.
2. Is there a lock or dependency with a lower limit?
3. Is the arrival rate below it? Allow for bursts.
4. If not, where does the line form, and what stops it growing?
5. How long is the wait at that length, and does it fit the promise?
6. Who is refused, and is it the right group?

Write down the numbers, then measure. When they don't match, the difference
usually points to something you didn't know about the system.
