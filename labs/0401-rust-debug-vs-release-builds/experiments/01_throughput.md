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

TODO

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

```sh
docker logs --tail 4 lab-rust-build-release
```
producing output:
```
t= 180s requests=  6049 reports=  6049 report_cpu_mean=0.73ms
t= 185s requests=  6663 reports=  6663 report_cpu_mean=0.73ms
t= 190s requests=   748 reports=   748 report_cpu_mean=0.72ms
```

