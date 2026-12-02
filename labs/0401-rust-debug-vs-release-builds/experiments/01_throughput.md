## Throughput and CPU per request

Tests **Prediction 1** (the debug build serves 10-30x fewer requests on
the same core). Both servers run the same source with the same data, each
on a core of its own, and `wrk` drives each one to saturation in turn. If
the builds differ only in how many instructions a request takes, then
throughput, CPU per request and the servers' own CPU time per `/report`
call should all differ by the same factor, with no errors and both cores
at 100%.

Start the analysis container and the lab, from this lab's directory:
```sh
docker compose -f ../tools/analysis/compose.yml up -d --build
docker compose -f compose.yml up -d --build --force-recreate
```
`--force-recreate` starts both servers fresh, with the release server
on its default `release` profile.

### Both builds do the same work

Each server prints its profile and the number of orders at startup:
```sh
docker logs lab-rust-build-debug | head -1
docker logs lab-rust-build-release | head -1
```
producing output:
```
profile=dev debug_assertions=true orders=50000
...
profile=release debug_assertions=false orders=50000
```

The debug server was built with the `dev` profile, where
`debug_assertions` is on, and the release server with `release`, where
it's off. `cfg!(debug_assertions)` is compiled into the binary, so this
confirms which profile each one is actually running, not just what the
image was told to build. Both hold the same 50,000 orders.

Both builds must return the same report, so they're doing the same work:
```sh
diff <(docker exec lab-analysis curl -s http://lab-rust-build-debug:8080/report) \
     <(docker exec lab-analysis curl -s http://lab-rust-build-release:8080/report) \
  && echo identical
docker exec lab-analysis curl -s http://lab-rust-build-release:8080/report | head -3
```
producing output:
```
identical
region-104 orders=215 revenue=681263.88
region-071 orders=227 revenue=654068.60
region-058 orders=229 revenue=651667.36
```

The two reports are byte for byte the same. Both builds filter the same
orders, add up the same totals and sort the regions into the same order,
so a `/report` call is the same work on both. Any difference below comes
from how the code was compiled, not from what it computes.

### Debug build: throughput and CPU per request

Read the container's CPU counter, run `wrk` for 10s with 4 connections,
then read the counter again. `wrk` runs on cores 2-3, away from both
servers:
```sh
CG=/host/sys/fs/cgroup/docker/$(docker inspect --format '{{.Id}}' lab-rust-build-debug)
before=$(docker exec lab-analysis awk '/usage_usec/ {print $2}' ${CG}/cpu.stat)
docker exec lab-analysis taskset -c 2-3 wrk -t2 -c4 -d10s --latency http://lab-rust-build-debug:8080/report
after=$(docker exec lab-analysis awk '/usage_usec/ {print $2}' ${CG}/cpu.stat)
echo "cpu_ms=$(( (after - before) / 1000 ))"
```
producing output:
```
Running 10s test @ http://lab-rust-build-debug:8080/report
  2 threads and 4 connections
  Thread Stats   Avg      Stdev     Max   +/- Stdev
    Latency    42.75ms    4.37ms  63.84ms   70.62%
    Req/Sec    46.62      6.33    60.00     62.76%
  Latency Distribution
     50%   41.75ms
     75%   44.79ms
     90%   49.28ms
     99%   54.51ms
  936 requests in 10.03s, 425.95KB read
Requests/sec:     93.33
Transfer/sec:     42.47KB
cpu_ms=10048
```

The debug build serves 93 req/s, with no errors (`wrk` prints a
`Non-2xx or Socket errors` line only when there are some).

It used 10,048ms of CPU in the 10.03s run: its one core was busy the
whole time. So 93 req/s is the most this build can do on a core.
Dividing the CPU time by the 936 requests gives **10.7ms of CPU per
request**.

Latency follows from that. With 4 connections and one core, a request
waits for the other 3 in flight and then runs, so it takes about 4 ×
10.7ms ≈ 43ms. That matches the 42.75ms average and the 41.75ms p50.
The latency here is queueing behind CPU work, not waiting on anything
else.

The server's own view, from the CPU clock of the thread handling each
call:
```sh
docker logs --tail 4 lab-rust-build-debug
```
producing output:
```
t= 105s requests=   183 reports=   183 report_cpu_mean=10.78ms
t= 110s requests=   469 reports=   469 report_cpu_mean=10.66ms
t= 115s requests=   288 reports=   288 report_cpu_mean=10.62ms
```

The server measures 10.6-10.8ms of CPU per `/report` call, on the CPU
clock of the thread doing the work. That's about the same as the 10.7ms
per request from the cgroup counter, so almost all of the server's CPU
goes into building the report. Parsing the request and writing the
response hardly register.

The request counts vary between windows because the 10s `wrk` run
doesn't line up with the 5s logging windows: 183 and 288 are the
partly covered ones at either end. The one fully inside the run, 469
requests in 5s, is the same 94 req/s `wrk` reports. The CPU time per
call stays the same in every window.

### Release build: throughput and CPU per request

The same measurement against the release build:
```sh
CG=/host/sys/fs/cgroup/docker/$(docker inspect --format '{{.Id}}' lab-rust-build-release)
before=$(docker exec lab-analysis awk '/usage_usec/ {print $2}' ${CG}/cpu.stat)
docker exec lab-analysis taskset -c 2-3 wrk -t2 -c4 -d10s --latency http://lab-rust-build-release:8080/report
after=$(docker exec lab-analysis awk '/usage_usec/ {print $2}' ${CG}/cpu.stat)
echo "cpu_ms=$(( (after - before) / 1000 ))"
```
producing output:
```
Running 10s test @ http://lab-rust-build-release:8080/report
  2 threads and 4 connections
  Thread Stats   Avg      Stdev     Max   +/- Stdev
    Latency     3.29ms    3.36ms  85.17ms   95.04%
    Req/Sec   672.70     50.36   727.00     92.50%
  Latency Distribution
     50%    2.83ms
     75%    3.88ms
     90%    5.73ms
     99%   13.56ms
  13459 requests in 10.05s, 5.98MB read
Requests/sec:   1338.57
Transfer/sec:    609.16KB
cpu_ms=10033
```

The release build serves 1,339 req/s on the same kind of core, again
with no errors. That's **14.3x** the debug build.

It also kept its core busy for the whole run: 10,033ms of CPU in 10.05s.
So both builds hit the same limit, one full core; the release build
just gets 14x more done with it. Dividing gives **0.75ms of CPU per
request**, against 10.7ms for debug: 14.4x, the same factor as the
throughput.

Latency scales the same way: 4 × 0.75ms ≈ 3ms, matching the 2.83ms p50.
The tail is longer in relative terms (p99 13.6ms, max 85ms). With
requests this short, an occasional delay in scheduling one of the 4
connection threads, or noise from the VM, is large compared with a
request. That's not part of this prediction, which is about how much
CPU each request takes.

```sh
docker logs --tail 4 lab-rust-build-release
```
producing output:
```
t= 180s requests=  6049 reports=  6049 report_cpu_mean=0.73ms
t= 185s requests=  6663 reports=  6663 report_cpu_mean=0.73ms
t= 190s requests=   748 reports=   748 report_cpu_mean=0.72ms
```


The server measures 0.72-0.73ms of CPU per `/report` call, close to the
0.75ms per request from the cgroup counter. As with the debug build,
almost all of the CPU goes into the report.

Comparing the server's own numbers, 10.66ms and 0.73ms, gives **14.6x**.
All three measurements agree: 14.3x in throughput, 14.4x in CPU per
request from the cgroup and 14.6x in CPU per call from inside the
server. That's at the lower end of the predicted 10-30x, and in line
with the predicted absolute numbers: under 1ms of CPU per request for
release, and 10-30ms for debug.

The two builds behave the same in every other way. Both run their core
at 100%, return identical responses and have no errors, and latency on
both is just queueing behind CPU work. The debug build isn't waiting on
locks, I/O or anything else. It does the same work with 14x as many CPU
cycles. From the outside, that looks like a service that simply needs
14x the cores.
