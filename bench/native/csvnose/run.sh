#!/bin/sh
# Builds (pinned by Cargo.lock) and runs the csv-nose candidate; bench/native.yaml runs it from this directory.
set -e
cargo build --release --quiet --locked
exec ./target/release/tablefile-csvnose
