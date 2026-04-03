package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"uuid-poc/internal/benchmark"
	"uuid-poc/internal/reporting"
)

// High-level read order for this file:
// 1. Scan the CLI flags in main to see which benchmark knobs exist.
// 2. Jump to benchmark.Run to see the orchestration flow.
// 3. Come back here to see how results are rendered and written.
//
// This file intentionally stays thin: it is only the CLI shell around the real
// benchmark engine.
//
// Output layout:
// - every benchmark execution creates one run folder
// - JSON and CSV artifacts are written inside that folder

// main wires CLI flags into the benchmark runner and emits the final reports.
func main() {
	cfg := benchmark.Config{}

	flag.IntVar(&cfg.Rows, "rows", 1_000_000, "rows to insert per strategy")
	flag.IntVar(&cfg.BatchSize, "batch-size", 1000, "rows per insert batch")
	flag.IntVar(&cfg.RandomReads, "random-reads", 200, "number of random point lookups")
	flag.IntVar(&cfg.Repetitions, "repetitions", 1, "full repetitions per strategy")
	flag.BoolVar(&cfg.SkipLoad, "skip-load", false, "skip the load benchmark and use existing data")
	flag.BoolVar(&cfg.SkipStorage, "skip-storage", false, "skip storage metrics")
	flag.BoolVar(&cfg.SkipRandom, "skip-random", false, "skip random read benchmarks")
	flag.BoolVar(&cfg.SkipSequential, "skip-sequential", false, "skip sequential scan benchmarks")
	flag.BoolVar(&cfg.Reset, "reset", false, "drop and recreate benchmark tables before running")
	flag.IntVar(&cfg.PayloadBytes, "payload-bytes", 32, "payload size in bytes")
	flag.StringVar(&cfg.ReadMode, "read-mode", "legacy", "read benchmark mode: legacy or bulk")
	flag.IntVar(&cfg.ReadBatchSize, "read-batch-size", 1000, "batch size for bulk read mode full-row fetches")
	flag.StringVar(&cfg.OutputJSON, "output-json", "results.json", "file name for JSON output inside the run folder")
	flag.StringVar(&cfg.OutputCSV, "output-csv", "results.csv", "file name for CSV output inside the run folder")
	flag.StringVar(&cfg.StrategyOrder, "strategy-order", "random", "strategy execution order: random or fixed")
	flag.BoolVar(&cfg.WarmCache, "warm-cache", false, "run an unmeasured warmup scan before warm reads")
	flag.BoolVar(&cfg.VacuumAnalyze, "vacuum-analyze", false, "use VACUUM ANALYZE after load instead of ANALYZE")
	flag.Uint64Var(&cfg.NodeID, "node-id", 0x001122334455, "48-bit node id for MAC+timestamp IDs")
	flag.BoolVar(&cfg.ColdReadRestart, "cold-read-restart", true, "restart containers before cold-ish read phases")

	var maxConns int
	flag.IntVar(&maxConns, "max-conns", 4, "pgx pool max connections per strategy")

	var restartTimeout string
	flag.StringVar(&restartTimeout, "restart-timeout", "60s", "timeout for database reconnect after restart")

	var outputDir string
	flag.StringVar(&outputDir, "output-dir", "runs", "parent directory where per-run result folders are created")
	flag.Parse()

	parsedTimeout, err := time.ParseDuration(restartTimeout)
	if err != nil {
		exitf("invalid --restart-timeout: %v", err)
	}
	cfg.RestartTimeout = parsedTimeout
	cfg.MaxConns = int32(maxConns)
	runDir, err := createRunDir(outputDir)
	if err != nil {
		exitf("create run output directory: %v", err)
	}
	cfg.OutputJSON = filepath.Join(runDir, filepath.Base(cfg.OutputJSON))
	cfg.OutputCSV = filepath.Join(runDir, filepath.Base(cfg.OutputCSV))

	ctx := context.Background()
	results, err := benchmark.Run(ctx, cfg)
	if err != nil {
		exitf("benchmark failed: %v", err)
	}

	fmt.Println(reporting.RenderConsole(results))

	if err := reporting.WriteJSON(cfg.OutputJSON, results); err != nil {
		exitf("write json output: %v", err)
	}
	if err := reporting.WriteCSV(cfg.OutputCSV, results); err != nil {
		exitf("write csv output: %v", err)
	}

	fmt.Printf("Run artifacts\n  JSON: %s\n  CSV: %s\n", cfg.OutputJSON, cfg.OutputCSV)
}

// exitf keeps CLI failures consistent and easy to spot in terminal usage.
func exitf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}

// createRunDir creates one timestamped folder per benchmark execution.
func createRunDir(parent string) (string, error) {
	if parent == "" {
		parent = "runs"
	}
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", err
	}
	name := "run-" + time.Now().UTC().Format("20060102-150405")
	path := filepath.Join(parent, name)
	if err := os.MkdirAll(path, 0o755); err != nil {
		return "", err
	}
	return path, nil
}
