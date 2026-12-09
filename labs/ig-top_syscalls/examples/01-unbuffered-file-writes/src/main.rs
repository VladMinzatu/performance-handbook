//! Appends log lines to a file at a fixed rate, either straight to a
//! `File` or through a `BufWriter`, picked by `MODE`:
//!
//! - `MODE=unbuffered` (bad, default): `writeln!` on a `std::fs::File`.
//!   `File` has no buffer, so every write becomes a `write()` syscall.
//! - `MODE=buffered` (good): the same `writeln!` calls on a
//!   `BufWriter<File>`, which collects them in an 8 KiB buffer and makes
//!   one `write()` when it fills up.
//!
//! Once a second it prints how many lines it wrote in that second, so the
//! `SYS_WRITE` count from `top_syscalls` can be turned into writes per line.

use std::env;
use std::fs::File;
use std::io::{self, BufWriter, Write};
use std::thread;
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

const LOG_PATH: &str = "/tmp/app.log";
/// Lines are written in batches, this many times a second.
const TICKS_PER_SEC: u64 = 100;

fn main() -> io::Result<()> {
    let mode = env::var("MODE").unwrap_or_else(|_| "unbuffered".into());
    let lines_per_sec: u64 = env::var("LINES_PER_SEC")
        .ok()
        .and_then(|v| v.parse().ok())
        .unwrap_or(10_000);
    let lines_per_tick = (lines_per_sec / TICKS_PER_SEC).max(1);

    let file = File::create(LOG_PATH)?;
    // Both modes are used through the same `Write` trait, so the loop below
    // doesn't know (or care) whether there's a buffer in between.
    let mut out: Box<dyn Write> = match mode.as_str() {
        "unbuffered" => Box::new(file),
        "buffered" => Box::new(BufWriter::new(file)),
        other => panic!("unknown MODE {other:?}, expected unbuffered or buffered"),
    };
    println!("mode={mode} lines_per_sec={lines_per_sec} path={LOG_PATH}");

    let tick = Duration::from_secs(1) / TICKS_PER_SEC as u32;
    let mut request_id: u64 = 0;
    let mut written_this_sec: u64 = 0;
    let mut sec_start = Instant::now();
    let mut next_tick = Instant::now();

    loop {
        for _ in 0..lines_per_tick {
            request_id += 1;
            let ts = SystemTime::now().duration_since(UNIX_EPOCH).unwrap().as_millis();
            writeln!(
                out,
                "ts={ts} level=info request_id={request_id} status=200 msg=\"request handled\""
            )?;
            written_this_sec += 1;
        }

        if sec_start.elapsed() >= Duration::from_secs(1) {
            println!("lines_written={written_this_sec}");
            written_this_sec = 0;
            sec_start = Instant::now();
        }

        // Fixed-rate pacing: sleep until the next tick, not for a fixed time,
        // so the rate doesn't drift when writing gets slower.
        next_tick += tick;
        if let Some(wait) = next_tick.checked_duration_since(Instant::now()) {
            thread::sleep(wait);
        }
    }
}
