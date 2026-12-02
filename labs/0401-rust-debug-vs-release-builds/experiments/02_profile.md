## What the profile shows

Tests **Prediction 2** (the profile tells the builds apart). The
previous experiment showed that the debug build needs about 14x the CPU
per request, but nothing in those numbers says *why*: from the outside,
it could just as well be a release build of slower code. This
experiment samples which function each server's core is running, and
looks at the shape of the profile rather than its absolute numbers.

The sampling is done with `bpftrace`'s `profile` probe: 999 times a
second, on every CPU, it records the user-space function that was
running at that instant, if the running thread belongs to the server's
cgroup. The innermost function at the moment of a sample is the *leaf*:
the function that was actually executing, rather than one of its
callers waiting for a call to return. With the server's core busy the
whole time, 10s gives about 10,000 samples. A function's share of the
samples is its share of the server's CPU time.

What to look for in each build:

- **How spread out the samples are**: how many distinct leaf functions
  there are, and what share of the samples the 15 hottest ones cover.
  Inlining merges small functions into their callers, so a release build
  should concentrate its samples in a few large functions.
- **Which code they're in**: the share of samples in functions from
  `core`, `alloc` and `std` (and `hashbrown`, the hash table behind
  `std`'s `HashMap`), against the server's own code (`server::`).
  `Iterator`, `Option` and `HashMap` are generic, so they're compiled
  inside the server's crate, but they keep the path of the crate that
  defines them. In a release build they're mostly inlined into
  `server::report`.

Start the analysis container and the lab, from this lab's directory, if
they aren't still running from the previous experiment:
```sh
docker compose -f ../tools/analysis/compose.yml up -d --build
docker compose -f compose.yml up -d --build
```

### Sampling and summarizing

Two shell functions, used for both builds. Paste them into the shell
you run the experiment from.

`bpftrace` can't name the functions in the server itself. It looks a
binary up by the path in the process's memory map,
`/usr/local/bin/server`, in its own container, where no such file
exists, so it prints bare addresses. [`symbolize.py`](../symbolize.py)
fills in the names: it reads the server's memory map from
`/proc/<pid>/maps` and the mapped files through `/proc/<pid>/root`, the
server's own filesystem, so it reads the same binary and libraries the
server runs. It decodes Rust's mangled symbol names, and prefixes
functions in shared libraries with the library's name
(`libc.so.6:memcpy`). It runs in the analysis container, which sees the
repo under `/workspace`, while the server is still running.

`sample` starts a 15s `wrk` run against a server in the background, waits
2s for it to get going, then samples the server's leaf functions for 10s,
names them, and saves the result to a file:
```sh
sample() {
  local cg=/host/sys/fs/cgroup/docker/$(docker inspect --format '{{.Id}}' "$1")
  local pid=$(docker inspect --format '{{.State.Pid}}' "$1")
  docker exec -d lab-analysis taskset -c 2-3 wrk -t2 -c4 -d15s "http://$1:8080/report"
  sleep 2
  docker exec lab-analysis sh -c "timeout -s INT 10 bpftrace -e '
profile:hz:999 /cgroup == cgroupid(\"${cg}\")/ { @leaf[ustack(1)] = count(); }' |
python3 /workspace/labs/0401-rust-debug-vs-release-builds/symbolize.py ${pid}" > "$2"
}
```
`bpftrace` may print a few `ERROR: failed to look up stack id` lines.
Those are samples for which it couldn't read a user stack, for example
when a thread was in the kernel at the time, and they show up in the
output as `@leaf[]`. They're a fraction of a percent of the samples.

`bpftrace` keeps separate entries for the same function, one per
address and thread. `summarize` adds them up per function and prints
the total number of samples, the number of distinct functions, the share
covered by the 15 hottest, the share per crate, and the 15 hottest
functions:
```sh
summarize() {
  awk '/^@leaf\[\]: / { sub(/^@leaf\[\]: /, ""); n["[no user stack]"] += $0; next }
       /^@leaf\[$/ {
         getline sym; getline cnt
         sub(/^[ \t]+/, "", sym); sub(/^\]: /, "", cnt)
         n[sym] += cnt
       }
       END { for (s in n) print n[s] "\t" s }' "$1" \
  | sort -t "$(printf '\t')" -k1,1nr \
  | awk -F '\t' '
       {
         total += $1; cnt[NR] = $1; name[NR] = $2
         c = "other"
         if (match($2, /^[^:<]+\.so[^:]*:/)) {
           c = "libs"
         } else if (match($2, /(core|alloc|std|hashbrown|server)::/)) {
           c = substr($2, RSTART, RLENGTH - 2)
         }
         crate[c] += $1
       }
       END {
         for (i = 1; i <= 15 && i <= NR; i++) top += cnt[i]
         printf "samples=%d functions=%d top15=%.1f%%\n", total, NR, 100 * top / total
         for (c in crate) printf "  %-10s %5.1f%%\n", c, 100 * crate[c] / total
         for (i = 1; i <= 15 && i <= NR; i++)
           printf "%6d %5.1f%%  %s\n", cnt[i], 100 * cnt[i] / total, substr(name[i], 1, 110)
       }'
}
```
A function is put under the first of `core`, `alloc`, `std`, `hashbrown`
or `server` that appears in its name, so `<alloc::vec::Vec<T> as
core::ops::Index>::index` counts as `alloc`. Functions in shared
libraries such as `libc` are `libs`. Anything else, such as samples
without a user stack and addresses with no symbol, is `other`.

### Debug build

```sh
sample lab-rust-build-debug /tmp/leaf-debug.txt
summarize /tmp/leaf-debug.txt
```
producing output:
```
samples=9935 functions=76 top15=79.2%
  server       2.5%
  std          8.9%
  core        67.7%
  other        5.5%
  libs         0.6%
  alloc        0.7%
  hashbrown   14.2%
  1153  11.6%  <core::hash::sip::Sip13Rounds as core::hash::sip::Sip>::d_rounds
  1109  11.2%  core::intrinsics::copy_nonoverlapping::precondition_check
  1038  10.4%  hashbrown::raw::RawTable<T,A>::find
   693   7.0%  <core::hash::sip::Sip13Rounds as core::hash::sip::Sip>::c_rounds
   546   5.5%  <core::hash::sip::Hasher<S> as core::hash::Hasher>::write
   542   5.5%  core::hash::sip::u8to64_le
   452   4.5%  std::collections::hash::map::Entry<K,V>::or_insert
   430   4.3%  core::ub_checks::maybe_is_nonoverlapping::runtime
   329   3.3%  core::cmp::Ord::min
   300   3.0%  [libc.so.6]
   276   2.8%  core::iter::adapters::filter::filter_fold::{{closure}}
   271   2.7%  core::hash::sip::Hasher<S>::reset
   250   2.5%  <std::hash::random::RandomState as core::hash::BuildHasher>::build_hasher
   244   2.5%  server::report::{{closure}}
   234   2.4%  _init
```

### Release build

```sh
sample lab-rust-build-release /tmp/leaf-release.txt
summarize /tmp/leaf-release.txt
```
producing output:
```
samples=9896 functions=28 top15=99.8%
  server      15.5%
  std          0.0%
  core        44.5%
  other        2.2%
  libs        13.3%
  alloc        0.1%
  hashbrown   24.5%
  2412  24.4%  hashbrown::rustc_entry::<impl hashbrown::map::HashMap<K,V,S,A>>::rustc_entry
  2332  23.6%  <core::hash::sip::Hasher<S> as core::hash::Hasher>::write
  2008  20.3%  core::hash::BuildHasher::hash_one
  1530  15.5%  server::serve
  1158  11.7%  libc.so.6:__memcmpeq
   201   2.0%  _init
   148   1.5%  libc.so.6:send
    29   0.3%  core::slice::sort::shared::smallsort::small_sort_general_with_scratch
    18   0.2%  core::slice::sort::stable::quicksort::quicksort
    11   0.1%  [libc.so.6]
     9   0.1%  hashbrown::raw::RawTable<T,A>::reserve_rehash
     7   0.1%  0xffffa2005590
     6   0.1%  libc.so.6:recv
     4   0.0%  core::fmt::write
     3   0.0%  core::fmt::Formatter::pad_integral
```
