// chardetng 1.0.0 (Firefox's detector of legacy charsets) on the cases of tests/cases/detect-csv.json, measured
// natively for the part 字符集探测 (launchpad gears/README.md section 2.3, step one). As bench/compare/parts.go does,
// a case passes when the charset detected decodes the file to the text the expected one does; a byte order mark is
// read first, as a reader of the file would (encoding_rs 0.8.44 Encoding::for_bom). It prints, per devkit v0.17.0
// gearbench, "cases <passed>/<total>", "mem <bytes>" when GEARBENCH_MEM=1 and GEARBENCH_COUNT times
// "value <ns> <cpu-ns> <B>", the bytes counted by the global allocator below.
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

fn detect(b: &[u8]) -> &'static encoding_rs::Encoding {
    if let Some((e, _)) = encoding_rs::Encoding::for_bom(b) {
        return e;
    }
    let mut d = chardetng::EncodingDetector::new(chardetng::Iso2022JpDetection::Allow);
    d.feed(b, true);
    d.guess(None, chardetng::Utf8Detection::Allow)
}

fn text(b: &[u8], e: &'static encoding_rs::Encoding) -> String {
    let (cow, _, _) = e.decode(b);
    cow.into_owned()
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
    let files: Vec<Vec<u8>> = cases
        .iter()
        .map(|c| base64::engine::general_purpose::STANDARD.decode(c["file"].as_str().unwrap()).unwrap())
        .collect();
    if std::env::args().nth(1).as_deref() == Some("export") {
        // tests/sources/chardetng-detect.json: the charset chardetng names for each case's file, the differential
        // reference of 字符集探测 (launchpad gears/README.md section 2.4).
        let entries: Vec<serde_json::Value> = cases
            .iter()
            .zip(&files)
            .map(|(c, b)| serde_json::json!({"note": c["note"], "encoding": detect(b).name()}))
            .collect();
        let doc = serde_json::json!({"reference": {"name": "chardetng", "version": "1.0.0", "runtime": "Rust 1.99.1",
            "settings": "EncodingDetector::new(Iso2022JpDetection::Allow), feed(all, true), guess(None, Utf8Detection::Allow); a byte order mark first (encoding_rs 0.8.44)"},
            "entries": entries});
        println!("{}", serde_json::to_string_pretty(&doc).unwrap());
        return;
    }
    let mut passed = 0;
    for (c, b) in cases.iter().zip(&files) {
        let got = detect(b);
        let want = encoding_rs::Encoding::for_label(c["encoding"]["name"].as_str().unwrap().as_bytes()).unwrap();
        let body = match encoding_rs::Encoding::for_bom(b) {
            Some((_, n)) => &b[n..],
            None => &b[..],
        };
        if got == want || text(body, got) == text(body, want) {
            passed += 1;
        }
    }
    println!("cases {}/{}", passed, cases.len());
    if std::env::var("GEARBENCH_MEM").as_deref() == Ok("1") {
        let before = LIVE.load(Ordering::Relaxed);
        for b in &files {
            std::hint::black_box(detect(b));
        }
        println!("mem {}", LIVE.load(Ordering::Relaxed) as i64 - before as i64);
    }
    let count: usize = std::env::var("GEARBENCH_COUNT").ok().and_then(|v| v.parse().ok()).unwrap_or(5);
    let k = files.len() as u128;
    for _ in 0..count {
        let a0 = ALLOCATED.load(Ordering::Relaxed);
        let (w0, c0) = (Instant::now(), cpu_ns());
        for b in &files {
            std::hint::black_box(detect(b));
        }
        let wall = w0.elapsed().as_nanos();
        let cpu = cpu_ns() - c0;
        println!("value {} {} {}", wall / k, cpu / k, (ALLOCATED.load(Ordering::Relaxed) - a0) as u128 / k);
    }
}
