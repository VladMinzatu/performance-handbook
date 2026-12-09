# `ig top_syscalls` (custom gadget)

`top_syscalls` is a custom Inspektor Gadget gadget, built in this lab. It
counts syscalls per process and syscall over a fixed interval and shows them
as a sorted top table. ig has no gadget that counts syscalls per container,
so before this, a check like "how many futex calls is this service making?"
needed a `bpftrace` one-liner. Its source is in [gadget/](./gadget). It is
built and run in `lab-analysis` (see [tools/](../tools/README.md)).

## What it sees

Every syscall entry in the selected containers, counted in the kernel in a
map keyed by (pid, syscall). Every `--map-fetch-interval`, ig reads the map,
emits it as one batch and clears it, so each table holds one interval's
counts. Fields:

| Field | What it tells you |
|---|---|
| `runtime.containerName` | Which container the calls came from |
| `syscall` | Syscall name (`SYS_FUTEX`, ...), resolved by ig for the host's architecture |
| `syscall_raw` | Raw syscall number (hidden in columns, present in JSON). Numbers differ between amd64 and arm64 |
| `proc.comm`, `proc.pid` | The process making the calls |
| `count` | Calls during the interval, summed over all the process's threads |

What it doesn't see: syscall arguments (such as futex ops), return values or
errors, or how long the calls take. It only counts entries. The process
fields are recorded on a process's first syscall in the interval, so:
- `proc.tid` is that first thread, not a per-thread breakdown
- a child that forks and then execs keeps the parent's name for that
  interval (a shell's `cat` child shows as `sh`)

## Build

The analysis image has the toolchain for `ig image build --local`: clang,
llvm, libbpf headers, and IG's gadget headers from the same release as `ig`.
Build again after every change to `program.bpf.c` or `gadget.yaml`:

```sh
docker exec lab-analysis ig image build --local -t top_syscalls:dev \
  /workspace/labs/ig-top_syscalls/gadget
```

After changing the structs in `program.bpf.c`, add `--update-metadata` to
sync `gadget.yaml`'s fields. Then delete the `targ_*` params it adds (they
come from `gadget/filter.h`), and fill in the descriptions.

Built images live in `lab-analysis`'s own filesystem, so recreating the
container removes them. Run the build again.

## Usage

Locally built gadgets aren't signed, so every run needs `--verify-image=false`.

```sh
# live top table, refreshed every 2s
docker exec -it lab-analysis ig run top_syscalls:dev --verify-image=false \
  -c <container> --map-fetch-interval 2s --sort -count --max-entries 10
# one 2s snapshot as JSON, for scripts (-t 3 stops after the first batch;
# --map-fetch-count limits the batches but doesn't make ig exit)
docker exec lab-analysis sh -c 'ig run top_syscalls:dev --verify-image=false \
  -c <container> --map-fetch-interval 2s -t 3 --sort -count -o json 2>/dev/null' \
  | jq -c '.[] | {comm: .proc.comm, pid: .proc.pid, syscall, count}'
# only one syscall
docker exec -it lab-analysis ig run top_syscalls:dev --verify-image=false \
  -c <container> --map-fetch-interval 2s -F syscall==SYS_FUTEX
```
Without `-c`, it counts every container on the host. Add `--host` to include
host processes.

## Quick test

A throwaway container running `cat` five times a second:

```sh
docker run -d --rm --name tsc-demo alpine \
  sh -c 'while true; do cat /etc/hostname >/dev/null; sleep 0.2; done'

docker exec -it lab-analysis ig run top_syscalls:dev --verify-image=false \
  -c tsc-demo --map-fetch-interval 2s --sort -count --max-entries 8
```

Expected output, per 2s table:
```
RUNTIME.CONTAINERNAME  SYSCALL           COMM  PID     TID     COUNT
tsc-demo               SYS_WAIT4         sh    516854  516854     40
tsc-demo               SYS_RT_SIGPROCM…  sh    516854  516854     40
tsc-demo               SYS_CLONE         sh    516854  516854     20
...
```
About 10 loops in 2s, each starting two children (`cat` and `sleep`), gives
20 `clone`, and the shell calls `wait4` twice per child, so 40. Counts
vary slightly between intervals because the loop isn't aligned with the
interval. The short-lived children show up lower down as separate small
rows, one per pid, each with one `execve`. To check a count from a script:

```sh
docker exec lab-analysis sh -c 'ig run top_syscalls:dev --verify-image=false \
  -c tsc-demo --map-fetch-interval 2s -t 3 -F syscall==SYS_CLONE -o json 2>/dev/null' \
  | jq -c '.[] | {comm: .proc.comm, syscall, count}'
# {"comm":"sh","syscall":"SYS_CLONE","count":20}

docker rm -f tsc-demo
```

## Clean up gadget

To manually remove the gadget without rebuilding the image or recreating the
analysis container:
```sh
docker exec lab-analysis ig image remove top_syscalls:dev   # optional; the Build step overwrites the tag
```

## Examples

1. [Unbuffered file writes](./examples/01-unbuffered-file-writes/README.md) -
   a Rust program appending log lines to a `File`, with and without a
   `BufWriter`.
