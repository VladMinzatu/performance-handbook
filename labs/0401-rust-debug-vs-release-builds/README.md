# Rust build profiles: a debug build runs ordinary iterator code 10x+ slower, and its profile is full of tiny std functions

Uses the shared lab infrastructure in [tools/](../tools/README.md). The
`analysis` container's `wrk`, cgroup CPU counters and `bpftrace` stack
sampling tell the two builds apart from the outside, without any help
from the server's own code.

## Background

`cargo build` and `cargo run` build with the **`dev` profile** unless
you pass `--release`. The two profiles produce very different machine
code from the same source:

| setting | `dev` (default) | `release` (`--release`) |
|---|---|---|
| `opt-level` | 0: no optimization, no inlining | 3: full optimization |
| `debug-assertions` | on: `debug_assert!` runs | off |
| `overflow-checks` | on: integer overflow panics | off: wraps |
| `debug` | full debug info | none |
| `incremental` | on | off |
| `codegen-units` | 256 | 16 |

The `dev` profile is built for fast compiles and good debugging, not for
speed. In C, unoptimized code is typically a few times slower than
optimized code. In Rust it's often 10-100x slower, because idiomatic Rust leans on the
optimizer more than most languages do.

**Rust's abstractions are zero-cost only after inlining.** A line such
as
```rust
orders.iter().filter(|o| o.paid).map(|o| o.qty * o.price).sum::<u64>()
```
is a chain of generic structs (`Filter<Map<Iter<Order>>>`) and closures.
Each element passes through `Iterator::next` on every adapter, two
closure calls, `Option` matching, an overflow-checked multiply and an
`Add::add` trait call. With `opt-level=3`, LLVM inlines all of it into
one tight loop, the same as a hand-written `for` loop and often
vectorized. With `opt-level=0`, every one of those is a real function
call, with its arguments written to the stack and read back. The same
goes for `Vec` indexing (`Index::index` plus a bounds check), `HashMap`
lookups (hashing through the `Hasher` trait, byte by byte), `String`
and slice operations, `Option`/`Result` combinators and `?`.

Linking against an optimized standard library doesn't help. `std` ships
precompiled in release mode, but almost everything code calls in it is
generic: `Vec<T>`, `HashMap<K, V>`, `Iterator` adapters, `Option<T>`.
Generic code is compiled again for each type it's used with
(*monomorphization*), inside the crate that uses it, at **that crate's**
`opt-level`. So in a debug build, most of `std` that a program runs is
unoptimized too. The same applies to every dependency, such as `serde`,
`regex` or `hyper`.

### How debug builds reach production

- A Dockerfile that runs `cargo build` and copies from `target/debug/`,
  or whose `CMD` is `cargo run`. It works, passes the tests, and nobody
  looks at it again.
- A development image, with a `cargo watch` loop or a dev profile,
  promoted to staging or production.
- Benchmarks and load tests run with `cargo run` or `cargo test`, whose
  numbers then end up in comparisons with other languages.
- `cargo install` builds release by default, but `cargo run` and
  `cargo build` don't.

A debug build fails in no obvious way. Requests succeed, error rates are
zero, and the service looks like it's just CPU-heavy. It needs 10x the
cores, autoscaling adds replicas to make up for it, and latency under
load is high. (Overflow checks can also make a debug build panic where a
release build silently wraps, but that's a correctness difference, not
the subject of this lab.)

### What to set

- **Build images with `--release`** and copy from `target/release/`.
- **Keep symbols in release builds instead of shipping a debug build to
  get them.** Release builds keep the symbol table by default (only
  debug info is stripped), which is enough for function names in a
  profile. For file and line numbers too, set `debug =
  "line-tables-only"` (or `debug = 1`) in `[profile.release]`. Debug
  info only adds to the binary's size: it doesn't change the generated
  code, so it doesn't slow anything down.
- **Make local debug builds usable** with `[profile.dev.package."*"]
  opt-level = 3`, which optimizes dependencies while keeping your own
  crate fast to rebuild. (Generic code from dependencies used in your
  crate is still compiled at your crate's level.)
- `lto`, `codegen-units = 1` and `panic = "abort"` squeeze out more in
  release builds, typically 5-20%. Those are tuning; the release profile
  itself is the order-of-magnitude fix.

### How it shows up

From the outside, a debug build looks like a service that's simply
expensive:

- **CPU per request is high.** CPU time from the container's cgroup
  (`cpu.stat` `usage_usec`) divided by requests served is 10x or more
  what it should be. On a fixed number of cores, the throughput ceiling
  is lower by the same factor.
- **The on-CPU profile is the giveaway.** In a release build, samples
  land in a few functions: the handler code with everything inlined into
  it, plus hashing and `memcpy`. In a debug build, they're spread over
  dozens of tiny generic functions from `core` and `alloc`:
  `Iterator::next` for each adapter, `Option::map`,
  `<u64 as Add>::add`, `Index::index`, `ptr::read`, SipHash's `write`.
  These functions exist in a release binary too, but they're inlined, so
  they rarely show up as a sampled function. A profile where the hottest
  functions are trivial `std` trait methods is a debug build.
- **Symbols and debug info don't tell them apart.** A release build with
  debug info enabled has the same `.debug_info` sections and nearly the
  same symbols; the binary's size doesn't settle it either. The profile
  does.

## Hypotheses

The same Rust server, built twice: once with `cargo build` (`dev`) and
once with `cargo build --release`. Each runs on its own dedicated core.
`GET /report` aggregates an in-memory table of 50,000 orders with
ordinary iterator and `HashMap` code: filter the paid orders, group them
by region, sum quantity × price, sort the regions by total and return
the top 10. `wrk` drives each server to saturation.

**Prediction 1: the debug build serves 10-30x fewer requests on the same
core.** The release build should handle `/report` in about 1ms of CPU,
so about 1,000 req/s on its one core; the debug build should take
10-30ms of CPU per request and saturate at about 30-100 req/s. Both
should return identical responses with zero errors, and both should
show their core at 100%. CPU per request (cgroup `usage_usec` ÷
requests) should differ by the same factor as throughput: the debug
build isn't waiting on anything, it's executing more instructions.

**Prediction 2: the profile tells the builds apart.** Sampling on-CPU
user stacks at 999Hz, the release build's top 15 leaf functions should
cover over 90% of samples, led by the report handler (with the iterator
chain inlined into it) and `HashMap` hashing. The debug build's samples
should spread over many more distinct leaf functions, with the top ones
being small generic functions from `core` and `alloc`
(`Iterator::next`, `Option` methods, arithmetic trait impls,
`ptr::read`/`write`, `Hasher::write`), and most samples landing in
`core::`/`alloc::`/`std::` code rather than in the server's own
functions.

**Prediction 3: debug info costs nothing at run time.** Rebuilding the
release server with `debug = true` (`RELEASE_PROFILE=release-debuginfo`)
should give the same throughput as plain release, to within a few
percent, while the binary grows several times larger. Release speed and
a debuggable binary aren't a trade-off.

## Setup

Start the analysis container and the lab, from this lab's directory:
```sh
docker compose -f ../tools/analysis/compose.yml up -d --build
docker compose -f compose.yml up -d --build
```
- `lab-rust-build-debug` - the server, built with `cargo build` (the
  `dev` profile). A small HTTP/1.1 server using only the standard
  library: a `TcpListener` and a thread per connection, with keep-alive.
  At startup it generates `ORDERS` (default 50,000) orders from a fixed
  seed, so both builds hold identical data. `GET /report` runs the
  aggregation described above and returns the top 10 regions as text;
  `GET /health` returns `ok` at once. Logs its profile at startup, then
  every 5s: requests served, `/report` calls and the mean CPU time per
  `/report` call, from the handling thread's CPU clock, so it doesn't
  count time spent waiting for the core. Pinned to one core with `cpuset`
  (`DEBUG_CPUS`, default `0`), so no CPU quota throttling gets mixed
  into the results.
- `lab-rust-build-release` - the same source built with `cargo build
  --profile ${RELEASE_PROFILE}` (default `release`, i.e. `--release`).
  `release-debuginfo` is a custom profile in `Cargo.toml` that inherits
  `release` and only sets `debug = true`. Pinned to its own core
  (`RELEASE_CPUS`, default `1`).

`wrk` runs in the analysis container, pinned to cores of its own with
`taskset`, so it doesn't compete with the servers. The default pinning
needs at least 4 cores. Both servers are on `labnet`. Observation
commands used in the experiments:
```sh
# each build's view: requests served and mean CPU time per /report call
docker logs --tail 5 lab-rust-build-debug
docker logs --tail 5 lab-rust-build-release

# both builds must return the same report
docker exec lab-analysis curl -s http://lab-rust-build-debug:8080/report
docker exec lab-analysis curl -s http://lab-rust-build-release:8080/report

# throughput and latency at saturation, 4 connections for 10s
docker exec lab-analysis taskset -c 2-3 wrk -t2 -c4 -d10s --latency http://lab-rust-build-debug:8080/report

# container ID and cgroup, for bpftrace's filter and the CPU counters
SRV=$(docker inspect --format '{{.Id}}' lab-rust-build-debug)
CG=/host/sys/fs/cgroup/docker/${SRV}

# CPU time used by the server, in microseconds. Read before and after a
# wrk run; the difference divided by wrk's request count is CPU per request.
docker exec lab-analysis grep usage_usec ${CG}/cpu.stat

# on-CPU leaf functions, sampled at 999Hz over 10s while wrk is running.
# Prints the 15 most frequent and the total number of samples.
docker exec lab-analysis sh -c "timeout -s INT 10 bpftrace -e '
profile:hz:999 /cgroup == cgroupid(\"${CG}\")/ { @leaf[ustack(1)] = count(); @samples = count(); }
END { print(@leaf, 15); clear(@leaf); }'"

# binary size of each build
docker exec lab-rust-build-debug ls -l /usr/local/bin/server
docker exec lab-rust-build-release ls -l /usr/local/bin/server
```

To rebuild the release server with debug info, set the profile when
recreating it. The debug server keeps running:
```sh
RELEASE_PROFILE=release-debuginfo docker compose -f compose.yml up -d --build release
```

## Experiments

See [Experiments directory](./experiments):
1. [Throughput and CPU per request](./experiments/01_throughput.md) -
   Prediction 1.
2. [What the profile shows](./experiments/02_profile.md) -
   Prediction 2.
3. [Release with debug info](./experiments/03_release_debuginfo.md) -
   Prediction 3.

## Tear down

```sh
docker compose -f compose.yml down
```
To stop the analysis container as well:
```sh
docker compose -f ../tools/analysis/compose.yml down
```
