# Unbuffered file writes

A process that appends log lines to a file at a fixed rate, the way an
application writes its own log file. It's written in Rust, where
`std::fs::File` has no buffer: every write on it is a `write()` syscall.
The one setting is `MODE`:

- `MODE=unbuffered` (bad, default): `writeln!(file, ...)` straight on the
  `File`.
- `MODE=buffered` (good): the same `writeln!` calls on a
  `BufWriter<File>`, which collects them in an 8 KiB buffer and calls
  `write()` once it's full.

The program writes `LINES_PER_SEC` lines (default 10,000) of about 74 bytes
each to `/tmp/app.log`, and prints how many lines it wrote each second.

Predictions:
1. Unbuffered makes *more* than one `write()` per line. `writeln!` passes
   the line to the writer in pieces: each literal part of the format string
   and each formatted argument separately. Without a buffer, each piece is
   its own syscall. The format string here has 3 literal parts and 2
   arguments, so expect 5 writes per line.
2. Buffered makes one `write()` per ~8 KiB, about 100 lines, so the
   `SYS_WRITE` count should drop by several hundred times while the lines
   written stay the same.

## Setup

Build `top_syscalls` (see the [gadget README](../../README.md#build)) and
start this example, from this directory:
```sh
docker compose up -d --build                  # MODE=unbuffered
MODE=buffered docker compose up -d            # switch to the good setting
docker logs -f sys01-applog                   # lines written per second
```
- `sys01-applog`: the writer. No network, no CPU limit.

Measure one 2s interval, top syscalls first:
```sh
docker exec lab-analysis sh -c 'ig run top_syscalls:dev --verify-image=false \
  -c sys01-applog --map-fetch-interval 2s -t 3 --sort -count -o json 2>/dev/null' \
  | jq -r '.[] | [.proc.comm, .syscall, .count] | @tsv'
```
Writes per line = `SYS_WRITE` count / (2 × `lines_written` from the logs).

## Bad setting: `MODE=unbuffered`

```sh
applog	SYS_WRITE	          100002
applog	SYS_CLOCK_NANOSLEEP	  200
```

## Good setting: `MODE=buffered`

```sh
applog	SYS_CLOCK_NANOSLEEP	  200
applog	SYS_WRITE	          193
```

## Clean up

```sh
docker compose down
```
