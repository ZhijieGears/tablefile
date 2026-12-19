#!/bin/sh
# Regenerates tests/sources/pyarrow-read-table.json and tests/sources/fastavro-read-table.json with pinned versions
# (tests/sources/reference.py); with a directory, tests/sources/written.json from the files the Gear wrote there:
#   d=$(mktemp -d); TABLEFILE_WRITTEN=$d go test -run TestReferenceReadsWrittenFiles . && tests/sources/reference.sh $d
# Run from the repository root. Needs uv 0.13 and network for the first run.
set -e
exec uv run --no-project --python 3.14 --with pyarrow==26.0.1 --with fastavro==1.14.0 --with numpy==2.5.5 --with cramjam==2.15.0 \
	python -I tests/sources/reference.py "$@"
