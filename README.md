# PostgreSQL Primary-Key Benchmark POC

This project benchmarks PostgreSQL primary-key behavior across three 128-bit ID strategies using three isolated PostgreSQL 18 containers and a Go runner:

1. `uuid_v4`
2. `uuid_v7`
3. `mac_ts`

Each strategy uses:

- the same PostgreSQL version: `postgres:18`
- the same container config
- the same table shape
- the same payload generation
- the same batching logic
- the same connection pool settings
- the same read logic

## What It Measures

For each strategy, the runner measures:

- write time for loading rows
- rows/sec during load
- table size
- index size
- total relation size
- random point reads:
  - 200 individual primary-key lookups
  - one `IN (...)` lookup
- sequential reads:
  - full table scan
  - ordered scan by primary key
- warm reads
- cold-ish reads

Outputs:

- console summary
- one folder per run under `runs/` by default
- `results.json` inside that run folder
- `results.csv` inside that run folder

## Storage Model

All three strategies are stored in PostgreSQL `uuid`.

### UUID v4

- Native PostgreSQL `uuid`
- Random insert pattern

### UUID v7

- Native PostgreSQL `uuid`
- Time-ordered insert pattern

### MAC + Timestamp

- Custom sortable 128-bit identifier
- Exactly 16 bytes
- Encoded into PostgreSQL `uuid`
- Not a standards-based UUID version

This choice keeps the storage fixed-width and avoids the overhead distortion of `text` or `bytea`.

## MAC + Timestamp Bit Layout

The custom `mac_ts` ID uses this 128-bit layout:

- `48 bits` timestamp in Unix milliseconds
- `48 bits` configurable node identifier
- `32 bits` per-millisecond sequence counter

Properties:

- mostly increasing
- concurrency-safe inside a process
- unique as long as the node ID is distinct and the per-millisecond sequence does not overflow

The node identifier is MAC-inspired but does not require reading a real NIC MAC address. By default the runner uses:

- `0x001122334455`

You can override it with:

- `--node-id`

## Schema

The benchmark table is:

```sql
CREATE TABLE IF NOT EXISTS benchmark_items (
    id uuid PRIMARY KEY,
    payload bytea NOT NULL,
    created_at timestamptz NOT NULL,
    ordinal bigint NOT NULL
);
```

Notes:

- `payload` defaults to `32` bytes
- `created_at` is deterministic per row
- `ordinal` exists to support fair cross-strategy random-read sampling by logical row position
- `ordinal` is not indexed

## Fairness Rules Implemented

- Same row count across all strategies
- Same schema shape
- Same PostgreSQL config across all three containers
- Same insert logic for all strategies
- Same transaction pattern for all strategies
- Same connection pool config for all strategies
- Same concurrency model for all strategies
- Same payload bytes and payload generator for all strategies
- Same random logical row positions across all strategies
- IDs generated in Go, never by PostgreSQL
- Strategy order controlled by `--strategy-order=random|fixed`
- Default order is `random`

## Warm vs Cold-ish Reads

The benchmark reports warm and cold-ish read results separately.

### Warm

- Measured in normal flow after load and optional warmup

### Cold-ish

- The runner attempts `docker compose restart <service>` before the read phase
- This can reduce PostgreSQL shared-buffer warmth
- It does not guarantee a truly cold OS page cache

Because of that, cold results are labeled `cold-ish`, not `cold`.

## Project Layout

```text
.
├── Makefile
├── README.md
├── docker-compose.yml
├── go.mod
├── go.sum
├── cmd
│   └── bench
│       └── main.go
├── internal
│   ├── benchmark
│   │   ├── benchmark.go
│   │   └── benchmark_test.go
│   ├── idgen
│   │   ├── idgen.go
│   │   └── idgen_test.go
│   ├── postgres
│   │   └── postgres.go
│   └── reporting
│       └── reporting.go
└── sql
    └── schema.sql
```

## Important Code Files

- [main.go](/home/romil/repos/uuid-poc/cmd/bench/main.go)
  CLI entry point and flag wiring
- [benchmark.go](/home/romil/repos/uuid-poc/internal/benchmark/benchmark.go)
  Benchmark orchestration, fairness controls, warm/cold-ish flow, environment metadata
- [idgen.go](/home/romil/repos/uuid-poc/internal/idgen/idgen.go)
  UUID v4, UUID v7, and custom MAC+timestamp ID generation
- [postgres.go](/home/romil/repos/uuid-poc/internal/postgres/postgres.go)
  Pool setup, schema management, inserts, storage queries, point reads, sequential scans
- [reporting.go](/home/romil/repos/uuid-poc/internal/reporting/reporting.go)
  Console rendering plus JSON and CSV output
- [schema.sql](/home/romil/repos/uuid-poc/sql/schema.sql)
  Reference schema

## Prerequisites

- Docker with Compose support
- Go installed locally

## Exact Run Commands

Start the databases:

```bash
make up
```

Run the benchmark with defaults:

```bash
make bench
```

Reset everything, including volumes:

```bash
make reset
```

Stop containers:

```bash
make down
```

Direct CLI usage:

```bash
go run ./cmd/bench \
  --rows 1000000 \
  --batch-size 1000 \
  --random-reads 200 \
  --repetitions 1 \
  --payload-bytes 32 \
  --strategy-order random \
  --output-dir runs \
  --output-json results.json \
  --output-csv results.csv
```

Example with reset and 3 repetitions:

```bash
go run ./cmd/bench \
  --reset \
  --rows 1000000 \
  --batch-size 1000 \
  --random-reads 200 \
  --repetitions 3 \
  --payload-bytes 32 \
  --strategy-order random \
  --output-dir runs \
  --output-json results.json \
  --output-csv results.csv
```

## Useful Flags

- `--rows`
- `--batch-size`
- `--random-reads`
- `--repetitions`
- `--skip-load`
- `--skip-storage`
- `--skip-random`
- `--skip-sequential`
- `--reset`
- `--payload-bytes`
- `--output-json`
- `--output-csv`
- `--output-dir`
- `--strategy-order=random|fixed`
- `--warm-cache`
- `--vacuum-analyze`
- `--max-conns`
- `--node-id`
- `--cold-read-restart`
- `--restart-timeout`

## Reporting

The console prints a warm summary table shaped like:

```text
Strategy | Write Time | Rows/sec | Table Size | Index Size | Total Size | Random (single) | Random (IN) | Seq Scan | Ordered Scan
```

It also prints a separate cold-ish read table.

JSON includes:

- environment metadata
- actual strategy order
- per-run timings
- storage metrics
- warm and cold-ish read results

CSV includes one summary row per strategy with warm and cold-ish aggregates.

By default the layout looks like:

```text
runs/
└── run-YYYYMMDD-HHMMSS/
    ├── results.json
    └── results.csv
```

## Environment Metadata

The runner captures and prints, where available:

- PostgreSQL version
- Go version
- CPU information
- RAM information
- Docker version

## What The Results Mean

- `uuid_v4` behaves like a random primary-key insert pattern
- `uuid_v7` behaves like a time-ordered primary-key insert pattern
- `mac_ts` behaves like a custom sortable primary-key insert pattern

Ordered IDs often improve B-tree locality, which can reduce page splits and improve insert behavior compared with fully random IDs.

## What Not To Conclude Blindly

- One local machine run is not universal truth
- Cold-ish results are not guaranteed to be fully cold at the OS cache level
- Sequential read results are sensitive to physical layout and cache state
- Absolute numbers depend on hardware, Docker settings, filesystem behavior, and background load

Use the benchmark for directional comparison, not as a universal law.

## Verification Performed Here

The Go code was validated with:

```bash
GOCACHE=/tmp/go-build GOMODCACHE=/tmp/go-mod go build ./...
GOCACHE=/tmp/go-build GOMODCACHE=/tmp/go-mod go test ./...
```

Unit tests cover:

- monotonic custom ID generation
- custom node-ID bounds
- deterministic row sampling
- deterministic payload generation

## Assumptions Made

- Docker Compose is available as `docker compose`
- PostgreSQL 18 image is available locally or can be pulled
- Using PostgreSQL `uuid` to store the custom sortable 16-byte ID is the fairest compact representation
- Cold-ish cache measurement via container restart is acceptable with the documented limitation that it is not a guaranteed fully cold-cache test
