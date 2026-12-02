//! The server under study: a small HTTP/1.1 server using only the
//! standard library. The same source is built with the `dev` profile
//! (`cargo build`) and the `release` profile (`cargo build --release`).
//!
//!   GET /report  aggregates the in-memory orders and returns the top 10
//!                regions by revenue
//!   GET /health  returns "ok" at once
//!
//! The orders are generated at startup from a fixed seed, so every build
//! holds identical data and returns an identical report.
//!
//! Logs every 5s: requests served, /report calls and the mean CPU time per
//! /report call (measured on the handling thread, so it doesn't include
//! time spent waiting for the core).
//!
//! Knobs (env):
//!
//!   ORDERS         number of orders to generate (default 50000)
//!   BUILD_PROFILE  set by the Dockerfile, only printed at startup

use std::collections::HashMap;
use std::io::{BufRead, BufReader, Write};
use std::net::{TcpListener, TcpStream};
use std::sync::Arc;
use std::sync::atomic::{AtomicU64, Ordering};
use std::thread;
use std::time::Duration;

const REGIONS: u64 = 200;

struct Order {
    region: String,
    qty: u64,
    price_cents: u64,
    paid: bool,
}

/// xorshift64: a tiny deterministic generator, so both builds get the
/// same orders without a dependency on the `rand` crate.
struct XorShift(u64);

impl XorShift {
    fn next(&mut self) -> u64 {
        let mut x = self.0;
        x ^= x << 13;
        x ^= x >> 7;
        x ^= x << 17;
        self.0 = x;
        x
    }
}

fn generate_orders(n: usize) -> Vec<Order> {
    let mut rng = XorShift(88172645463325252);
    (0..n)
        .map(|_| Order {
            region: format!("region-{:03}", rng.next() % REGIONS),
            qty: 1 + rng.next() % 10,
            price_cents: 100 + rng.next() % 100_000,
            // About 80% of orders are paid.
            paid: rng.next() % 5 != 0,
        })
        .collect()
}

/// Ordinary Rust: filter, map, fold into a HashMap, sort, take, format.
/// In a release build the iterator chain is inlined into one loop; in a
/// debug build every adapter, closure and trait call is a real call.
fn report(orders: &[Order]) -> String {
    let by_region: HashMap<&str, (u64, u64)> = orders
        .iter()
        .filter(|o| o.paid)
        .map(|o| (o.region.as_str(), o.qty * o.price_cents))
        .fold(HashMap::new(), |mut acc, (region, total)| {
            let entry = acc.entry(region).or_insert((0, 0));
            entry.0 += 1;
            entry.1 += total;
            acc
        });

    let mut rows: Vec<(&str, (u64, u64))> = by_region.into_iter().collect();
    rows.sort_by(|a, b| b.1.1.cmp(&a.1.1).then(a.0.cmp(b.0)));

    rows.iter()
        .take(10)
        .map(|(region, (count, cents))| {
            format!("{region} orders={count} revenue={}.{:02}\n", cents / 100, cents % 100)
        })
        .collect()
}

// CPU time of the calling thread, from clock_gettime(CLOCK_THREAD_CPUTIME_ID).
// The standard library has no wrapper for it, so it's declared directly.
// The layout of timespec matches 64-bit Linux (amd64 and arm64).
#[repr(C)]
struct Timespec {
    tv_sec: i64,
    tv_nsec: i64,
}

unsafe extern "C" {
    fn clock_gettime(clock_id: i32, tp: *mut Timespec) -> i32;
}

const CLOCK_THREAD_CPUTIME_ID: i32 = 3;

fn thread_cpu_nanos() -> u64 {
    let mut ts = Timespec { tv_sec: 0, tv_nsec: 0 };
    // SAFETY: ts is a valid, writable timespec for the duration of the call.
    unsafe { clock_gettime(CLOCK_THREAD_CPUTIME_ID, &mut ts) };
    ts.tv_sec as u64 * 1_000_000_000 + ts.tv_nsec as u64
}

#[derive(Default)]
struct Stats {
    requests: AtomicU64,
    reports: AtomicU64,
    report_cpu_nanos: AtomicU64,
}

/// Serves one keep-alive connection until the client closes it.
fn serve(stream: TcpStream, orders: &[Order], stats: &Stats) -> std::io::Result<()> {
    stream.set_nodelay(true)?;
    let mut reader = BufReader::new(stream.try_clone()?);
    let mut writer = stream;
    let mut line = String::new();

    loop {
        // Request line, e.g. "GET /report HTTP/1.1".
        line.clear();
        if reader.read_line(&mut line)? == 0 {
            return Ok(()); // client closed the connection
        }
        let path = line.split_whitespace().nth(1).unwrap_or("").to_string();

        // Skip the headers, up to the empty line. Only GETs without a body
        // are expected.
        loop {
            line.clear();
            if reader.read_line(&mut line)? == 0 {
                return Ok(());
            }
            if line == "\r\n" || line == "\n" {
                break;
            }
        }

        let (status, body) = match path.as_str() {
            "/report" => {
                let t0 = thread_cpu_nanos();
                let body = report(orders);
                stats.report_cpu_nanos.fetch_add(thread_cpu_nanos() - t0, Ordering::Relaxed);
                stats.reports.fetch_add(1, Ordering::Relaxed);
                ("200 OK", body)
            }
            "/health" => ("200 OK", "ok\n".to_string()),
            _ => ("404 Not Found", "not found\n".to_string()),
        };
        stats.requests.fetch_add(1, Ordering::Relaxed);

        write!(
            writer,
            "HTTP/1.1 {status}\r\nContent-Type: text/plain\r\nContent-Length: {}\r\n\r\n{body}",
            body.len()
        )?;
    }
}

fn log_stats(stats: &Stats) {
    let mut elapsed = 0;
    loop {
        thread::sleep(Duration::from_secs(5));
        elapsed += 5;
        let requests = stats.requests.swap(0, Ordering::Relaxed);
        let reports = stats.reports.swap(0, Ordering::Relaxed);
        let cpu = stats.report_cpu_nanos.swap(0, Ordering::Relaxed);
        let mean_ms = if reports > 0 { cpu as f64 / reports as f64 / 1e6 } else { 0.0 };
        println!("t={elapsed:4}s requests={requests:6} reports={reports:6} report_cpu_mean={mean_ms:.2}ms");
    }
}

fn main() {
    let n: usize = std::env::var("ORDERS").ok().and_then(|v| v.parse().ok()).unwrap_or(50_000);
    let profile = std::env::var("BUILD_PROFILE").unwrap_or_else(|_| "unknown".to_string());
    // cfg!(debug_assertions) is true in the dev profile and false in release.
    println!("profile={profile} debug_assertions={} orders={n}", cfg!(debug_assertions));

    // Leaked on purpose: the orders and stats live for the whole process,
    // and a &'static reference can be shared with every thread.
    let orders: &'static [Order] = generate_orders(n).leak();
    let stats: Arc<Stats> = Arc::new(Stats::default());

    let s = Arc::clone(&stats);
    thread::spawn(move || log_stats(&s));

    let listener = TcpListener::bind("0.0.0.0:8080").expect("bind :8080");
    for stream in listener.incoming() {
        match stream {
            Ok(stream) => {
                let stats = Arc::clone(&stats);
                thread::spawn(move || {
                    let _ = serve(stream, orders, &stats);
                });
            }
            Err(e) => eprintln!("accept: {e}"),
        }
    }
}
