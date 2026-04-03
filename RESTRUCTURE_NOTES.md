# Repo Restructure Notes

This file is a brainstorming guide for cleaning up the benchmark repo after the recent iterations.

## Why Restructure

The project grew in layers:

- original benchmark flow
- reporting/output improvements
- comments/documentation pass
- separate bulk-read mode
- run-folder output organization

That means the repo now works more like an evolving experiment than a neatly separated project.

The main issue is not that the repo is unusable. The issue is that multiple benchmark ideas now live in the same execution path, which makes the structure harder to reason about.

## What Feels Mixed Right Now

### 1. Two benchmark styles live in one runner

Current code supports:

- legacy read benchmark
- bulk two-step read benchmark

These are both valid, but they are different benchmark philosophies.

That suggests the code should separate:

- shared benchmark infrastructure
- benchmark mode selection
- mode-specific execution and reporting

### 2. Reporting knows too much about benchmark variants

The reporting layer now needs to understand:

- legacy read columns
- bulk read columns

That makes reporting less generic and more conditional than it should be.

### 3. Benchmark orchestration is carrying too many responsibilities

`internal/benchmark/benchmark.go` currently handles:

- config validation
- strategy ordering
- load benchmark
- random reads
- sequential reads
- bulk reads
- warmup logic
- restart logic
- environment metadata
- helper functions

This is workable, but it is no longer easy to scan.

### 4. README likely needs to describe multiple benchmark modes explicitly

The repo now has at least two read-benchmark interpretations:

- legacy mode
- bulk application-style mode

That should probably be documented as separate benchmark modes, not just separate flags buried in CLI usage.

## Recommended Restructure Direction

The cleanest direction is:

1. keep one CLI entrypoint
2. move shared logic into common packages
3. split benchmark execution by mode
4. split reporting by mode where necessary

## Suggested Target Structure

```text
.
├── README.md
├── RESTRUCTURE_NOTES.md
├── Makefile
├── docker-compose.yml
├── cmd/
│   └── bench/
│       └── main.go
├── internal/
│   ├── app/
│   │   └── config.go
│   ├── benchmark/
│   │   ├── runner.go
│   │   ├── common.go
│   │   ├── legacy_reads.go
│   │   ├── bulk_reads.go
│   │   ├── load.go
│   │   ├── storage.go
│   │   └── environment.go
│   ├── idgen/
│   ├── postgres/
│   ├── reporting/
│   │   ├── console.go
│   │   ├── csv.go
│   │   ├── json.go
│   │   ├── legacy_summary.go
│   │   └── bulk_summary.go
│   └── model/
│       └── results.go
└── sql/
```

## Minimal Restructure Option

If you want the least disruptive cleanup, do this:

### In `internal/benchmark`

Split:

- `benchmark.go`

Into:

- `runner.go`
- `load.go`
- `legacy_reads.go`
- `bulk_reads.go`
- `helpers.go`

### In `internal/reporting`

Split:

- `reporting.go`

Into:

- `console.go`
- `csv.go`
- `json.go`
- `summaries.go`

This is probably the best “small cleanup” path.

## Stronger Restructure Option

If you want a cleaner long-term design, do this:

### Create a dedicated results/model package

Move all benchmark data structs into:

- `internal/model/results.go`

Examples:

- `Config`
- `Results`
- `StrategyResult`
- `WriteRun`
- `StorageRun`
- `LatencyRun`
- `ScanRun`
- `BulkReadRun`

Why:

- benchmark execution should not also define every data model
- reporting and execution both depend on these types

### Separate benchmark modes by file

Have one clear file per read strategy:

- `legacy_reads.go`
- `bulk_reads.go`

That makes the difference between modes obvious.

## Suggested Boundaries

### `cmd/bench/main.go`

Should only do:

- parse CLI flags
- build config
- call the runner
- print/write output

### `internal/benchmark/runner.go`

Should do:

- top-level orchestration
- mode selection
- repetitions
- strategy ordering

### `internal/benchmark/load.go`

Should do:

- ID generation during load
- payload generation
- insert batching
- analyze/vacuum

### `internal/benchmark/legacy_reads.go`

Should do:

- random point reads
- `IN` reads
- sequential scans
- ordered scans

### `internal/benchmark/bulk_reads.go`

Should do:

- fetch ordered IDs
- batch full-row fetch
- report step 1 / step 3 / total

### `internal/benchmark/environment.go`

Should do:

- Go version
- PostgreSQL version
- CPU / memory
- Docker version

### `internal/reporting/*`

Should do:

- shape final console output
- write JSON
- write CSV
- isolate legacy vs bulk summary formatting

## Questions To Decide Before Refactoring

### 1. Are legacy mode and bulk mode equally important?

If yes:

- keep both first-class

If no:

- choose one as the primary benchmark
- move the other into an “experimental” or “alternate mode” area

### 2. Is this repo a benchmark lab or one polished benchmark tool?

If it is a lab:

- multiple modes are fine
- structure should emphasize experiments

If it is a polished tool:

- one clear benchmark story is better
- secondary modes should be very explicitly separated

### 3. Do you want results schemas to stay unified?

Right now the JSON/CSV includes fields for multiple modes.

You need to decide:

- one large shared schema with zero-values when unused

or

- mode-specific result sections

Mode-specific sections are usually cleaner.

## Recommended Immediate Cleanup Steps

If I were restructuring this repo, I would do these in order:

1. Move all result/config structs into a dedicated model file
2. Split benchmark execution into:
   - runner
   - load
   - legacy read mode
   - bulk read mode
3. Split reporting into:
   - console
   - CSV
   - JSON
4. Rewrite README so benchmark modes are clearly named
5. Decide whether legacy mode stays primary or bulk mode becomes primary

## My Current Recommendation

If your main real-world question is now:

- “Which ID strategy is better for application-style bulk retrieval?”

then I would make the bulk-read mode the primary documented benchmark mode, and keep the older legacy read mode as a secondary compatibility mode.

That would make the repo’s purpose clearer.

## Practical Next Step

After brainstorming, choose one of these directions:

### Option A: Small cleanup

- keep all current behavior
- split large files
- improve readability only

### Option B: Productize current repo

- choose a primary benchmark mode
- make the repo structure reflect that choice
- move alternate modes into clearly labeled modules

### Option C: Benchmark lab

- keep multiple benchmark styles
- organize by benchmark mode
- document each mode like a separate experiment

## Suggested Decision

If you are unsure, choose:

- Option B

It gives the repo a clear center without throwing away the exploratory work already done.
