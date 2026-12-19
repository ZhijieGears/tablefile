// csv-nose 2.0.1 (the Table Uniformity Method of García, Data Science 7(2) (2024), in Rust) on the cases of
// tests/cases/detect-csv.json, measured natively for the part CSV 方言探测 (launchpad gears/README.md section 2.3,
// step one). Each file is decoded to UTF-8 in its expected charset first (encoding_rs 0.8.44), as the Go candidates
// get it; a case passes as in bench/compare/parts.go: the delimiter and the header expected, and the quote when the
// file quotes a field. It prints, per devkit v0.17.0 gearbench, "cases <passed>/<total>", "mem <bytes>" when
// GEARBENCH_MEM=1 and GEARBENCH_COUNT times "value <ns> <cpu-ns> <B>", the bytes counted by the global allocator.
use base64::Engine;
use std::alloc::{GlobalAlloc, Layout, System};
use std::sync::atomic::{AtomicUsize, Ordering};
use std::time::Instant;

struct Counting;

static ALLOCATED: AtomicUsize = AtomicUsize::new(0);
static LIVE: AtomicUsize = AtomicUsize::new(0);

unsafe impl GlobalAlloc for Counting {
    unsafe fn alloc(&self, layout: Layout) -> *mut u8 {
        ALLOCATED.fetch_add(layout.size(), Ordering::Relaxed);
        LIVE.fetch_add(layout.size(), Ordering::Relaxed);
        unsafe { System.alloc(layout) }
    }
    unsafe fn dealloc(&self, ptr: *mut u8, layout: Layout) {
        LIVE.fetch_sub(layout.size(), Ordering::Relaxed);
        unsafe { System.dealloc(ptr, layout) }
    }
}

#[global_allocator]
static GLOBAL: Counting = Counting;

struct Guess {
    delimiter: u8,
    quote: Option<u8>,
    header: bool,
}

fn sniff(text: &[u8]) -> Option<Guess> {
    let s = csv_nose::Sniffer::new();
    let m = s.sniff_bytes(text).ok()?;
    Some(Guess { delimiter: m.dialect.delimiter, quote: m.dialect.quote.char(), header: m.dialect.header.has_header_row })
}

fn cpu_ns() -> u128 {
    let mut ts = std::mem::MaybeUninit::<[i64; 2]>::uninit();
    // SAFETY: clock_gettime writes a struct timespec (two longs on Linux x86-64) for CLOCK_PROCESS_CPUTIME_ID (2).
    unsafe {
        unsafe extern "C" {
            fn clock_gettime(clock: i32, ts: *mut [i64; 2]) -> i32;
        }
        clock_gettime(2, ts.as_mut_ptr());
        let t = ts.assume_init();
        t[0] as u128 * 1_000_000_000 + t[1] as u128
    }
}

fn main() {
    let raw = std::fs::read_to_string("../../../tests/cases/detect-csv.json").expect("detect-csv.json");
    let doc: serde_json::Value = serde_json::from_str(&raw).expect("JSON");
    let cases = doc["cases"].as_array().expect("cases");
    let texts: Vec<Vec<u8>> = cases
        .iter()
        .map(|c| {
            let b = base64::engine::general_purpose::STANDARD.decode(c["file"].as_str().unwrap()).unwrap();
            let (e, body) = match encoding_rs::Encoding::for_bom(&b) {
                Some((e, n)) => (e, &b[n..]),
                None => (encoding_rs::Encoding::for_label(c["encoding"]["name"].as_str().unwrap().as_bytes()).unwrap(), &b[..]),
            };
            e.decode_without_bom_handling(body).0.into_owned().into_bytes()
        })
        .collect();
    let mut passed = 0;
    for (c, t) in cases.iter().zip(&texts) {
        let want = &c["dialect"];
        let delim = want["delimiter"].as_str().unwrap().as_bytes()[0];
        let quote = want["quote"].as_str().unwrap().as_bytes()[0];
        let header = c["header"].as_bool().unwrap();
        if let Some(g) = sniff(t) {
            let quoted = t.windows(2).any(|w| w[0] == quote && w[1] == delim);
            if g.delimiter == delim && g.header == header && (!quoted || g.quote == Some(quote)) {
                passed += 1;
            }
        }
    }
    println!("cases {}/{}", passed, cases.len());
    if std::env::var("GEARBENCH_MEM").as_deref() == Ok("1") {
        let before = LIVE.load(Ordering::Relaxed);
        for t in &texts {
            std::hint::black_box(sniff(t).map(|g| g.delimiter));
        }
        println!("mem {}", LIVE.load(Ordering::Relaxed) as i64 - before as i64);
    }
    let count: usize = std::env::var("GEARBENCH_COUNT").ok().and_then(|v| v.parse().ok()).unwrap_or(5);
    let k = texts.len() as u128;
    for _ in 0..count {
        let a0 = ALLOCATED.load(Ordering::Relaxed);
        let (w0, c0) = (Instant::now(), cpu_ns());
        for t in &texts {
            std::hint::black_box(sniff(t).map(|g| g.delimiter));
        }
        let wall = w0.elapsed().as_nanos();
        let cpu = cpu_ns() - c0;
        println!("value {} {} {}", wall / k, cpu / k, (ALLOCATED.load(Ordering::Relaxed) - a0) as u128 / k);
    }
}
