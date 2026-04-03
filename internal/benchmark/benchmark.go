package benchmark

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"uuid-poc/internal/idgen"
	"uuid-poc/internal/postgres"
)

// Benchmark package measures PostgreSQL performance across three ID generation strategies:
// 1. UUID v4 (random) - random distribution, causes index fragmentation
// 2. UUID v7 (time-ordered) - sequential, less fragmentation, better cache locality
// 3. MAC timestamp (custom) - timestamp + node ID + sequence, also sequential
//
// For each strategy, the benchmark measures:
// - Insert performance (batch timing percentiles)
// - Storage size (table + index, fragmentation effect)
// - Read latency (point lookups, with and without caching)
// - Full-scan throughput (sequential reads, with and without ordering)
//
// By testing with/without VACUUM and with warm/cold caches, you see realistic performance
// across production scenarios (unvacuumed tables, different cache states).

// High-level read order for this file:
// 1. Run: top-level benchmark flow across all strategies.
// 2. runStrategy: everything that happens for one strategy.
// 3. runLoad: how writes are generated and timed.
// 4. runRandomSingle / runRandomIN / runSequential: how reads are measured.
// 5. samplePositions / deterministicPayload: fairness helpers shared by all runs.
//
// If you only want to verify the main design decisions, focus on:
// - strategy ordering
// - shared random positions
// - Go-side ID generation
// - warm vs cold-ish reads
// - identical insert/read mechanics

// Config is the full set of runtime knobs exposed by the CLI.
type Config struct {
	// Rows is the number of rows loaded into each strategy's database.
	Rows int `json:"rows"`
	// BatchSize is the number of rows inserted per write batch.
	BatchSize int `json:"batch_size"`
	// RandomReads is the number of logical row positions sampled for random reads.
	RandomReads int `json:"random_reads"`
	// Repetitions is the number of full benchmark passes per strategy.
	Repetitions int `json:"repetitions"`
	// Reset drops and recreates the table before benchmark execution.
	Reset bool `json:"reset"`
	// PayloadBytes controls the deterministic payload size stored in each row.
	PayloadBytes int `json:"payload_bytes"`
	// OutputJSON is the path for the full machine-readable JSON report.
	OutputJSON string `json:"output_json"`
	// OutputCSV is the path for the compact CSV summary.
	OutputCSV string `json:"output_csv"`
	// SkipLoad omits the insert phase and expects compatible preloaded data.
	SkipLoad bool `json:"skip_load"`
	// SkipStorage omits relation-size measurements.
	SkipStorage bool `json:"skip_storage"`
	// SkipRandom omits the random point-read benchmarks.
	SkipRandom bool `json:"skip_random"`
	// SkipSequential omits the full-scan benchmarks.
	SkipSequential bool `json:"skip_sequential"`
	// StrategyOrder controls whether strategy execution is fixed or randomized.
	StrategyOrder string `json:"strategy_order"`
	// WarmCache performs an unmeasured pre-scan before warm read measurements.
	WarmCache bool `json:"warm_cache"`
	// ReadMode keeps the legacy read benchmark by default and enables the new
	// two-step bulk-read benchmark only when explicitly requested.
	ReadMode string `json:"read_mode"`
	// ReadBatchSize is the full-row fetch batch size used by the bulk read mode.
	ReadBatchSize int `json:"read_batch_size"`
	// VacuumAnalyze switches post-load stats refresh from ANALYZE to VACUUM ANALYZE.
	// ANALYZE only updates statistics; VACUUM ANALYZE also compacts storage by removing dead rows.
	// Use this to measure how fragmentation (from random vs sequential IDs) affects queries.
	VacuumAnalyze bool `json:"vacuum_analyze"`
	// MaxConns is the shared pgx pool size used for each database target.
	MaxConns int32 `json:"max_conns"`
	// NodeID is the 48-bit machine-style identifier used by the custom mac_ts generator.
	NodeID uint64 `json:"node_id"`
	// ColdReadRestart enables the container-restart step before cold-ish reads.
	ColdReadRestart bool `json:"cold_read_restart"`
	// RestartTimeout bounds how long the runner waits for a restarted database.
	RestartTimeout time.Duration `json:"restart_timeout"`
}

// Results is the top-level report object written to JSON and summarized in the console.
type Results struct {
	// StartedAt is when the benchmark run began in UTC.
	StartedAt time.Time `json:"started_at"`
	// FinishedAt is when the benchmark run completed in UTC.
	FinishedAt time.Time `json:"finished_at"`
	// Config records the exact CLI/runtime configuration used for the run.
	Config Config `json:"config"`
	// Environment captures host and runtime metadata for interpretation.
	Environment Environment `json:"environment"`
	// StrategyOrder shows the actual execution order used in this run.
	StrategyOrder []string `json:"strategy_order"`
	// Strategies contains the detailed measurements for each ID strategy.
	Strategies []*StrategyResult `json:"strategies"`
	// Notes contains caveats or missing-data explanations collected during the run.
	Notes []string `json:"notes"`
	// RandomSeed is the seed used when randomizing strategy order.
	RandomSeed int64 `json:"random_seed"`
	// PositionSeed is the seed used when generating shared logical sample positions.
	PositionSeed int64 `json:"position_seed"`
	// ColdReadStatus summarizes whether cold-ish restart-based reads were available.
	ColdReadStatus string `json:"cold_read_status"`
}

// Environment captures host/runtime metadata so benchmark output has context.
type Environment struct {
	// PostgresVersion is the server version reported by PostgreSQL.
	PostgresVersion string `json:"postgres_version"`
	// GoVersion is the local Go toolchain version.
	GoVersion string `json:"go_version"`
	// CPU is a best-effort human-readable CPU description.
	CPU string `json:"cpu"`
	// Memory is a best-effort human-readable RAM summary.
	Memory string `json:"memory"`
	// DockerVersion is the detected Docker server version when available.
	DockerVersion string `json:"docker_version"`
	// OS is the Go runtime operating system name.
	OS string `json:"os"`
	// Arch is the Go runtime architecture name.
	Arch string `json:"arch"`
}

// StrategyResult contains every measurement collected for one ID strategy.
type StrategyResult struct {
	// Strategy is the logical strategy key: uuid_v4, uuid_v7, or mac_ts.
	Strategy string `json:"strategy"`
	// Service is the docker-compose service name backing this strategy.
	Service string `json:"service"`
	// IDStorage records the PostgreSQL storage type used for the primary key.
	IDStorage string `json:"id_storage"`
	// Description is a human-readable summary of the ID strategy.
	Description string `json:"description"`
	// Rows is the target row count for this strategy.
	Rows int `json:"rows"`
	// WriteRuns contains all insert/load benchmark iterations.
	WriteRuns []WriteRun `json:"write_runs"`
	// StorageRuns contains the relation-size measurements per iteration.
	StorageRuns []StorageRun `json:"storage_runs"`
	// RandomSingleWarmRuns stores warm-cache single-point lookup results.
	RandomSingleWarmRuns []LatencyRun `json:"random_single_warm_runs"`
	// RandomINWarmRuns stores warm-cache IN-query lookup results.
	RandomINWarmRuns []LatencyRun `json:"random_in_warm_runs"`
	// RandomSingleColdRuns stores cold-ish single-point lookup results.
	RandomSingleColdRuns []LatencyRun `json:"random_single_cold_runs"`
	// RandomINColdRuns stores cold-ish IN-query lookup results.
	RandomINColdRuns []LatencyRun `json:"random_in_cold_runs"`
	// SeqWarmRuns stores warm-cache full table scan results without ORDER BY.
	SeqWarmRuns []ScanRun `json:"seq_warm_runs"`
	// OrderedWarmRuns stores warm-cache scans ordered by primary key.
	OrderedWarmRuns []ScanRun `json:"ordered_warm_runs"`
	// SeqColdRuns stores cold-ish full table scan results without ORDER BY.
	SeqColdRuns []ScanRun `json:"seq_cold_runs"`
	// OrderedColdRuns stores cold-ish scans ordered by primary key.
	OrderedColdRuns []ScanRun `json:"ordered_cold_runs"`
	// BulkByIDRuns stores the new two-step application-style bulk reads ordered by id.
	BulkByIDRuns []BulkReadRun `json:"bulk_by_id_runs"`
	// BulkByCreatedAtRuns stores the new two-step application-style bulk reads ordered by created_at.
	BulkByCreatedAtRuns []BulkReadRun `json:"bulk_by_created_at_runs"`
	// PrimaryKeyIndex records the index definition reported by PostgreSQL.
	PrimaryKeyIndex string `json:"primary_key_index"`
	// Metadata contains strategy-specific notes such as ID layout details.
	Metadata map[string]string `json:"metadata"`
}

// WriteRun stores one full load iteration.
type WriteRun struct {
	// Iteration is the 1-based repetition number for this write run.
	Iteration int `json:"iteration"`
	// TotalMS is the total elapsed load time in milliseconds.
	TotalMS float64 `json:"total_ms"`
	// RowsPerSec is the effective load throughput.
	RowsPerSec float64 `json:"rows_per_sec"`
	// BatchP50MS is the median per-batch insert duration.
	BatchP50MS float64 `json:"batch_p50_ms"`
	// BatchP95MS is the 95th percentile per-batch insert duration.
	BatchP95MS float64 `json:"batch_p95_ms"`
	// BatchMinMS is the fastest observed batch duration.
	BatchMinMS float64 `json:"batch_min_ms"`
	// BatchMaxMS is the slowest observed batch duration.
	BatchMaxMS float64 `json:"batch_max_ms"`
	// BatchCount is the number of insert batches executed.
	BatchCount int `json:"batch_count"`
	// AnalyzeMode records whether ANALYZE or VACUUM ANALYZE was used post-load.
	AnalyzeMode string `json:"analyze_mode"`
}

// StorageRun stores the mandatory relation-size measurements for one iteration.
type StorageRun struct {
	// Iteration is the 1-based repetition number for this storage snapshot.
	Iteration int `json:"iteration"`
	// TableSizeBytes is pg_relation_size for the benchmark table.
	TableSizeBytes int64 `json:"table_size_bytes"`
	// IndexSizeBytes is pg_indexes_size for the benchmark table.
	IndexSizeBytes int64 `json:"index_size_bytes"`
	// TotalSizeBytes is pg_total_relation_size for the benchmark table.
	TotalSizeBytes int64 `json:"total_size_bytes"`
	// BytesPerRow is an approximate total-size-per-row figure.
	BytesPerRow float64 `json:"bytes_per_row"`
	// IndexName is the primary-key index name reported by PostgreSQL.
	IndexName string `json:"index_name"`
	// IndexDefinition is the full primary-key index definition text.
	IndexDefinition string `json:"index_definition"`
	// IndexType records the index method, expected to be btree here.
	IndexType string `json:"index_type"`
}

// LatencyRun represents either repeated point lookups or one IN-query lookup run.
type LatencyRun struct {
	// Iteration is the 1-based repetition number for this read run.
	Iteration int `json:"iteration"`
	// CacheState labels the run as warm or cold-ish.
	CacheState string `json:"cache_state"`
	// TotalMS is the total elapsed time of the lookup run.
	TotalMS float64 `json:"total_ms"`
	// AverageMS is the average latency across measured lookups.
	AverageMS float64 `json:"average_ms"`
	// P50MS is the median latency across measured lookups.
	P50MS float64 `json:"p50_ms"`
	// P95MS is the 95th percentile latency across measured lookups.
	P95MS float64 `json:"p95_ms"`
	// MinMS is the fastest observed lookup latency.
	MinMS float64 `json:"min_ms"`
	// MaxMS is the slowest observed lookup latency.
	MaxMS float64 `json:"max_ms"`
	// Count is the number of logical lookups attempted.
	Count int `json:"count"`
	// RowsReturned is the number of rows returned by the query or query set.
	RowsReturned int `json:"rows_returned"`
}

// ScanRun stores one streaming full-table read measurement.
type ScanRun struct {
	// Iteration is the 1-based repetition number for this scan run.
	Iteration int `json:"iteration"`
	// CacheState labels the run as warm or cold-ish.
	CacheState string `json:"cache_state"`
	// Query identifies whether the scan was unordered or ordered by primary key.
	Query string `json:"query"`
	// TotalMS is the full elapsed time for streaming the result set.
	TotalMS float64 `json:"total_ms"`
	// RowsPerSec is the scan throughput over the streamed rows.
	RowsPerSec float64 `json:"rows_per_sec"`
	// RowsReturned is the total number of rows observed during the scan.
	RowsReturned int `json:"rows_returned"`
}

// BulkReadRun stores one two-step bulk retrieval measurement:
// 1. fetch all IDs in a chosen order
// 2. fetch full rows back in fixed-size batches
type BulkReadRun struct {
	// Iteration is the 1-based repetition number for this bulk read run.
	Iteration int `json:"iteration"`
	// Flow identifies whether IDs were first ordered by id or by created_at.
	Flow string `json:"flow"`
	// Step1MS is the time to fetch the ordered ID list.
	Step1MS float64 `json:"step1_ms"`
	// Step3MS is the total time spent fetching full rows back in batches.
	Step3MS float64 `json:"step3_ms"`
	// TotalMS is the combined duration of step 1 and step 3.
	TotalMS float64 `json:"total_ms"`
	// RowsPerSec is the effective throughput over all fetched rows.
	RowsPerSec float64 `json:"rows_per_sec"`
	// BatchCount is the number of full-row fetch batches used in step 3.
	BatchCount int `json:"batch_count"`
	// ReadBatchSize is the configured batch size for step 3.
	ReadBatchSize int `json:"read_batch_size"`
	// RowsReturned is the number of rows returned by the full bulk-read flow.
	RowsReturned int `json:"rows_returned"`
}

// --- Top-level orchestration ---

// Run is the top-level coordinator: validate config, choose strategy order,
// generate shared random positions, and execute every benchmark phase.
func Run(ctx context.Context, cfg Config) (Results, error) {
	if cfg.Rows <= 0 {
		return Results{}, errors.New("rows must be > 0")
	}
	if cfg.BatchSize <= 0 {
		return Results{}, errors.New("batch-size must be > 0")
	}
	if cfg.RandomReads <= 0 {
		return Results{}, errors.New("random-reads must be > 0")
	}
	if cfg.Repetitions <= 0 {
		return Results{}, errors.New("repetitions must be > 0")
	}
	if cfg.PayloadBytes <= 0 {
		return Results{}, errors.New("payload-bytes must be > 0")
	}
	if cfg.ReadBatchSize <= 0 {
		cfg.ReadBatchSize = 1000
	}
	if cfg.MaxConns <= 0 {
		cfg.MaxConns = 4
	}
	if cfg.ReadMode == "" {
		cfg.ReadMode = "legacy"
	}
	if cfg.ReadMode != "legacy" && cfg.ReadMode != "bulk" {
		return Results{}, fmt.Errorf("read-mode must be legacy or bulk, got %q", cfg.ReadMode)
	}
	if cfg.RestartTimeout <= 0 {
		cfg.RestartTimeout = time.Minute
	}

	results := Results{
		StartedAt:      time.Now().UTC(),
		Config:         cfg,
		RandomSeed:     time.Now().UTC().UnixNano(),
		PositionSeed:   42,
		ColdReadStatus: "enabled",
		Environment:    collectEnvironment(),
	}

	targets := postgres.DefaultTargets()
	orderedTargets, err := orderTargets(targets, cfg.StrategyOrder, results.RandomSeed)
	if err != nil {
		return results, err
	}
	for _, target := range orderedTargets {
		results.StrategyOrder = append(results.StrategyOrder, target.Strategy)
	}

	if len(orderedTargets) > 0 {
		pool, err := postgres.WaitForReady(ctx, orderedTargets[0], cfg.MaxConns, cfg.RestartTimeout)
		if err != nil {
			return results, err
		}
		version, err := postgres.QueryPostgresVersion(ctx, pool)
		if err == nil {
			results.Environment.PostgresVersion = version
		}
		pool.Close()
	}

	positions := samplePositions(cfg.Rows, min(cfg.RandomReads, cfg.Rows), results.PositionSeed)
	positionSet := make(map[int64]struct{}, len(positions))
	for _, pos := range positions {
		positionSet[pos] = struct{}{}
	}

	coldReadAllowed := cfg.ColdReadRestart
	for _, target := range orderedTargets {
		strategyResult, err := runStrategy(ctx, cfg, target, positions, positionSet, coldReadAllowed)
		if err != nil {
			return results, err
		}
		if strategyResult.Metadata["cold_reads"] == "unavailable" {
			coldReadAllowed = false
			results.ColdReadStatus = "partially_unavailable"
			results.Notes = append(results.Notes, fmt.Sprintf("%s cold-ish reads were skipped because the service could not be restarted or reconnected", target.Strategy))
		}
		results.Strategies = append(results.Strategies, strategyResult)
	}

	results.FinishedAt = time.Now().UTC()
	if !cfg.ColdReadRestart {
		results.ColdReadStatus = "disabled"
	}
	if results.Environment.PostgresVersion == "" {
		results.Notes = append(results.Notes, "PostgreSQL version metadata could not be collected")
	}
	if results.Environment.DockerVersion == "" || results.Environment.DockerVersion == "unavailable" {
		results.Notes = append(results.Notes, "Docker version metadata was unavailable from the local environment")
	}
	return results, nil
}

// --- Per-strategy orchestration ---

// runStrategy executes all requested phases for one database target while
// preserving the same rules around reset, warm reads, and cold-ish restarts.
func runStrategy(
	ctx context.Context,
	cfg Config,
	target postgres.Target,
	positions []int64,
	positionSet map[int64]struct{},
	coldReadAllowed bool,
) (*StrategyResult, error) {
	pool, err := postgres.WaitForReady(ctx, target, cfg.MaxConns, cfg.RestartTimeout)
	if err != nil {
		return nil, err
	}
	defer func() {
		if pool != nil {
			pool.Close()
		}
	}()

	result := &StrategyResult{
		Strategy:    target.Strategy,
		Service:     target.Service,
		IDStorage:   "uuid",
		Rows:        cfg.Rows,
		Description: strategyDescription(target.Strategy),
		Metadata: map[string]string{
			"cold_reads": "enabled",
		},
	}
	if target.Strategy == "mac_ts" {
		result.Metadata["id_note"] = "custom sortable 128-bit identifier encoded into PostgreSQL uuid"
		result.Metadata["bit_layout"] = "48-bit timestamp(ms) | 48-bit node id | 32-bit sequence"
	} else {
		result.Metadata["id_note"] = "native PostgreSQL uuid"
	}

	for iteration := 1; iteration <= cfg.Repetitions; iteration++ {
		var sampledIDs map[int64]string
		if !cfg.SkipLoad {
			if err := postgres.ResetSchema(ctx, pool); err != nil {
				return nil, err
			}
			writeRun, ids, err := runLoad(ctx, cfg, pool, target.Strategy, positionSet, iteration)
			if err != nil {
				return nil, err
			}
			result.WriteRuns = append(result.WriteRuns, writeRun)
			sampledIDs = ids
		} else {
			if err := postgres.EnsureSchema(ctx, pool); err != nil {
				return nil, err
			}
			sampledIDs, err = postgres.FetchIDsByOrdinals(ctx, pool, positions)
			if err != nil {
				return nil, err
			}
		}

		orderedIDs, err := idsForPositions(positions, sampledIDs)
		if err != nil {
			return nil, err
		}

		rowCount, err := postgres.CountRows(ctx, pool)
		if err != nil {
			return nil, err
		}
		if rowCount < cfg.Rows {
			return nil, fmt.Errorf("%s contains %d rows, expected at least %d", target.Strategy, rowCount, cfg.Rows)
		}

		// Pre-load data into shared buffers for warm-cache reads.
		// This simulates a busy production database where the data is already cached.
		if cfg.WarmCache && (!cfg.SkipRandom || !cfg.SkipSequential || (cfg.ReadMode == "bulk" && !cfg.SkipSequential)) {
			_, _ = postgres.SequentialScan(ctx, pool, false)
		}

		// Measure physical storage size to detect fragmentation differences.
		// Random IDs (uuid_v4) scatter through B-tree index, leaving gaps.
		// Sequential IDs (uuid_v7, mac_ts) fill index pages sequentially, less fragmentation.
		if !cfg.SkipStorage {
			metrics, err := postgres.QueryStorageMetrics(ctx, pool, rowCount)
			if err != nil {
				return nil, err
			}
			result.StorageRuns = append(result.StorageRuns, StorageRun{
				Iteration:       iteration,
				TableSizeBytes:  metrics.TableSizeBytes, // Size of actual data rows
				IndexSizeBytes:  metrics.IndexSizeBytes, // Size of primary key index (usually larger for random IDs)
				TotalSizeBytes:  metrics.TotalSizeBytes, // Combined table + index size
				BytesPerRow:     metrics.BytesPerRow,    // Average bytes per row (higher with fragmentation)
				IndexName:       metrics.IndexName,
				IndexDefinition: metrics.IndexDef,
				IndexType:       metrics.IndexType,
			})
			result.PrimaryKeyIndex = metrics.IndexDef
		}

		// Test warm-cache point lookups with two methods:
		// 1. Single queries: measure individual lookup latency
		// 2. Batch IN queries: measure throughput of looking up multiple IDs at once
		if !cfg.SkipRandom {
			singleWarm, err := runRandomSingle(ctx, pool, orderedIDs, iteration, "warm")
			if err != nil {
				return nil, err
			}
			inWarm, err := runRandomIN(ctx, pool, orderedIDs, iteration, "warm")
			if err != nil {
				return nil, err
			}
			result.RandomSingleWarmRuns = append(result.RandomSingleWarmRuns, singleWarm)
			result.RandomINWarmRuns = append(result.RandomINWarmRuns, inWarm)
		}

		if cfg.ReadMode == "bulk" && !cfg.SkipSequential {
			bulkByID, err := runBulkRead(ctx, pool, cfg.ReadBatchSize, "id", iteration)
			if err != nil {
				return nil, err
			}
			bulkByCreatedAt, err := runBulkRead(ctx, pool, cfg.ReadBatchSize, "created_at", iteration)
			if err != nil {
				return nil, err
			}
			result.BulkByIDRuns = append(result.BulkByIDRuns, bulkByID)
			result.BulkByCreatedAtRuns = append(result.BulkByCreatedAtRuns, bulkByCreatedAt)
		} else if !cfg.SkipSequential {
			seqWarm, err := runSequential(ctx, pool, false, iteration, "warm")
			if err != nil {
				return nil, err
			}
			orderedWarm, err := runSequential(ctx, pool, true, iteration, "warm")
			if err != nil {
				return nil, err
			}
			result.SeqWarmRuns = append(result.SeqWarmRuns, seqWarm)
			result.OrderedWarmRuns = append(result.OrderedWarmRuns, orderedWarm)
		}

		// Cold-ish reads: restart the container to flush OS page cache and PostgreSQL shared buffers.
		// This simulates a database that was just restarted and force reads from disk.
		// Compare cold vs warm to measure cache effectiveness for each ID strategy.
		if cfg.ReadMode != "bulk" && coldReadAllowed && (!cfg.SkipRandom || !cfg.SkipSequential) {
			pool.Close()
			pool = nil
			// docker compose restart: flushes caches and brings DB back online
			restartedPool, err := restartPool(ctx, target, cfg)
			if err != nil {
				result.Metadata["cold_reads"] = "unavailable"
				coldReadAllowed = false
				continue
			}
			pool = restartedPool

			if !cfg.SkipRandom {
				singleCold, err := runRandomSingle(ctx, pool, orderedIDs, iteration, "cold-ish")
				if err != nil {
					return nil, err
				}
				inCold, err := runRandomIN(ctx, pool, orderedIDs, iteration, "cold-ish")
				if err != nil {
					return nil, err
				}
				result.RandomSingleColdRuns = append(result.RandomSingleColdRuns, singleCold)
				result.RandomINColdRuns = append(result.RandomINColdRuns, inCold)
			}

			if !cfg.SkipSequential {
				seqCold, err := runSequential(ctx, pool, false, iteration, "cold-ish")
				if err != nil {
					return nil, err
				}
				orderedCold, err := runSequential(ctx, pool, true, iteration, "cold-ish")
				if err != nil {
					return nil, err
				}
				result.SeqColdRuns = append(result.SeqColdRuns, seqCold)
				result.OrderedColdRuns = append(result.OrderedColdRuns, orderedCold)
			}
		}
	}

	return result, nil
}

// --- Write benchmark path ---

// runLoad generates IDs and payloads in Go, inserts rows in equal-sized batches,
// records batch timing percentiles, and remembers sampled ordinals for later reads.
func runLoad(
	ctx context.Context,
	cfg Config,
	pool *pgxpool.Pool,
	strategy string,
	positionSet map[int64]struct{},
	iteration int,
) (WriteRun, map[int64]string, error) {
	gen, err := generatorForStrategy(strategy, cfg.NodeID)
	if err != nil {
		return WriteRun{}, nil, err
	}

	selectedIDs := make(map[int64]string, len(positionSet))
	batchDurations := make([]time.Duration, 0, int(math.Ceil(float64(cfg.Rows)/float64(cfg.BatchSize))))
	baseTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	start := time.Now()
	for offset := 0; offset < cfg.Rows; offset += cfg.BatchSize {
		batchSize := min(cfg.BatchSize, cfg.Rows-offset)
		rows := make([]postgres.Row, 0, batchSize)
		for i := 0; i < batchSize; i++ {
			ordinal := int64(offset + i)
			id, err := gen.Next()
			if err != nil {
				return WriteRun{}, nil, err
			}
			if _, wanted := positionSet[ordinal]; wanted {
				selectedIDs[ordinal] = id.String()
			}
			rows = append(rows, postgres.Row{
				ID:        id.String(),
				Payload:   deterministicPayload(cfg.PayloadBytes, ordinal),
				CreatedAt: baseTime.Add(time.Duration(ordinal) * time.Millisecond),
				Ordinal:   ordinal,
			})
		}

		// Measure time for this specific batch insert
		batchStart := time.Now()
		if err := postgres.InsertBatch(ctx, pool, rows); err != nil {
			return WriteRun{}, nil, err
		}
		batchDurations = append(batchDurations, time.Since(batchStart))
	}

	// After all inserts, update query planner statistics.
	// If VacuumAnalyze is true, also compact storage (removes dead rows/index entries).
	// This affects read performance: compacted storage is faster but takes time.
	// By measuring both paths, we see if ID ordering (sequential vs random) matters under realistic conditions.
	if err := postgres.Analyze(ctx, pool, cfg.VacuumAnalyze); err != nil {
		return WriteRun{}, nil, err
	}

	total := time.Since(start)
	return WriteRun{
		Iteration:   iteration,
		TotalMS:     durationMS(total),
		RowsPerSec:  float64(cfg.Rows) / total.Seconds(),
		BatchP50MS:  durationMS(percentile(batchDurations, 0.50)),
		BatchP95MS:  durationMS(percentile(batchDurations, 0.95)),
		BatchMinMS:  durationMS(minDuration(batchDurations)),
		BatchMaxMS:  durationMS(maxDuration(batchDurations)),
		BatchCount:  len(batchDurations),
		AnalyzeMode: analyzeMode(cfg.VacuumAnalyze),
	}, selectedIDs, nil
}

// --- Read benchmark path ---

// runRandomSingle measures one point-select per sampled ID.
// Each ID is queried individually, measuring latency per lookup.
// Use this to detect how ID ordering affects index traversal efficiency.
func runRandomSingle(ctx context.Context, pool *pgxpool.Pool, ids []string, iteration int, cacheState string) (LatencyRun, error) {
	durations := make([]time.Duration, 0, len(ids))
	totalStart := time.Now()
	// Query each ID separately, tracking how long each lookup takes
	for _, id := range ids {
		start := time.Now()
		if err := postgres.PointSelect(ctx, pool, id); err != nil {
			return LatencyRun{}, err
		}
		durations = append(durations, time.Since(start))
	}
	total := time.Since(totalStart)
	return LatencyRun{
		Iteration:    iteration,
		CacheState:   cacheState,
		TotalMS:      durationMS(total),
		AverageMS:    durationMS(total) / float64(len(ids)),
		P50MS:        durationMS(percentile(durations, 0.50)),
		P95MS:        durationMS(percentile(durations, 0.95)),
		MinMS:        durationMS(minDuration(durations)),
		MaxMS:        durationMS(maxDuration(durations)),
		Count:        len(ids),
		RowsReturned: len(ids),
	}, nil
}

// runRandomIN measures the batched lookup variant using a single IN query.
// Instead of querying each ID individually, all IDs are looked up in one SQL query.
// This measures throughput vs latency; single IN query is faster than many individual queries.
func runRandomIN(ctx context.Context, pool *pgxpool.Pool, ids []string, iteration int, cacheState string) (LatencyRun, error) {
	start := time.Now()
	rowsReturned, err := postgres.INSelect(ctx, pool, ids)
	if err != nil {
		return LatencyRun{}, err
	}
	total := time.Since(start)
	totalMS := durationMS(total)
	// Return single timing for the entire query (not per-row, unlike runRandomSingle)
	return LatencyRun{
		Iteration:    iteration,
		CacheState:   cacheState,
		TotalMS:      totalMS,
		AverageMS:    totalMS,
		P50MS:        totalMS,
		P95MS:        totalMS,
		MinMS:        totalMS,
		MaxMS:        totalMS,
		Count:        len(ids),
		RowsReturned: rowsReturned,
	}, nil
}

// runSequential measures a full stream over all rows, with or without ORDER BY id.
// Tests full-table scan performance. Sequential IDs may fill memory pages better,
// leading to faster scans. Without ORDER, measures scan using natural storage order.
func runSequential(ctx context.Context, pool *pgxpool.Pool, ordered bool, iteration int, cacheState string) (ScanRun, error) {
	start := time.Now()
	count, err := postgres.SequentialScan(ctx, pool, ordered)
	if err != nil {
		return ScanRun{}, err
	}
	total := time.Since(start)
	// Query name tells us whether results came from natural order or sorted by primary key
	queryName := "full_table_scan"
	if ordered {
		queryName = "ordered_by_primary_key"
	}
	return ScanRun{
		Iteration:    iteration,
		CacheState:   cacheState,
		Query:        queryName,
		TotalMS:      durationMS(total),
		RowsPerSec:   float64(count) / total.Seconds(),
		RowsReturned: count,
	}, nil
}

// runBulkRead measures the new application-style two-step workflow:
// 1. fetch all IDs in a chosen order
// 2. fetch full rows back in fixed-size batches
func runBulkRead(ctx context.Context, pool *pgxpool.Pool, batchSize int, orderBy string, iteration int) (BulkReadRun, error) {
	step1Start := time.Now()
	ids, err := postgres.FetchIDsOrdered(ctx, pool, orderBy)
	if err != nil {
		return BulkReadRun{}, err
	}
	step1Duration := time.Since(step1Start)

	step3Start := time.Now()
	rowsReturned := 0
	batchCount := 0
	for offset := 0; offset < len(ids); offset += batchSize {
		end := offset + batchSize
		if end > len(ids) {
			end = len(ids)
		}
		count, err := postgres.FetchFullRowsByIDs(ctx, pool, ids[offset:end])
		if err != nil {
			return BulkReadRun{}, err
		}
		rowsReturned += count
		batchCount++
	}
	step3Duration := time.Since(step3Start)
	total := step1Duration + step3Duration

	flow := "ordered_by_id_plus_batch_fetch"
	if orderBy == "created_at" {
		flow = "ordered_by_created_at_plus_batch_fetch"
	}

	return BulkReadRun{
		Iteration:     iteration,
		Flow:          flow,
		Step1MS:       durationMS(step1Duration),
		Step3MS:       durationMS(step3Duration),
		TotalMS:       durationMS(total),
		RowsPerSec:    float64(rowsReturned) / total.Seconds(),
		BatchCount:    batchCount,
		ReadBatchSize: batchSize,
		RowsReturned:  rowsReturned,
	}, nil
}

// --- Cold-ish cache behavior ---

// restartPool is the cold-ish cache mechanism: restart one container, then wait
// for the corresponding PostgreSQL service to accept connections again.
func restartPool(ctx context.Context, target postgres.Target, cfg Config) (*pgxpool.Pool, error) {
	cmd := exec.CommandContext(ctx, "docker", "compose", "restart", target.Service)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("restart %s: %w (%s)", target.Service, err, strings.TrimSpace(string(output)))
	}
	time.Sleep(2 * time.Second)
	return postgres.WaitForReady(ctx, target, cfg.MaxConns, cfg.RestartTimeout)
}

// --- Fairness helpers and shared utilities ---

// orderTargets optionally randomizes strategy order to reduce benchmark-order bias.
// Running uuid_v4 first might give different results than running it last due to cache warming.
// By randomizing or fixing the order, we isolate ID strategy differences from execution order effects.
func orderTargets(targets []postgres.Target, mode string, seed int64) ([]postgres.Target, error) {
	ordered := slices.Clone(targets)
	switch mode {
	case "", "random":
		rng := rand.New(rand.NewSource(seed))
		rng.Shuffle(len(ordered), func(i, j int) {
			ordered[i], ordered[j] = ordered[j], ordered[i]
		})
	case "fixed":
	default:
		return nil, fmt.Errorf("unsupported strategy-order %q", mode)
	}
	return ordered, nil
}

// generatorForStrategy binds the strategy label to its Go-side ID generator.
// Generates IDs on the Go side before inserting, so all strategies test the same insert path.
// This isolates ID efficiency from database-side generation differences.
func generatorForStrategy(strategy string, nodeID uint64) (idgen.Generator, error) {
	switch strategy {
	case "uuid_v4":
		return &idgen.UUIDv4Generator{}, nil
	case "uuid_v7":
		return &idgen.UUIDv7Generator{}, nil
	case "mac_ts":
		return idgen.NewMACTimestampGenerator(nodeID)
	default:
		return nil, fmt.Errorf("unknown strategy %q", strategy)
	}
}

// samplePositions creates one deterministic set of logical row positions that
// will be reused for every strategy's random-read benchmark.
// This ensures all ID strategies test against the same random sample of row numbers,
// making comparisons fair (not measuring randomness differences, only ID efficiency).
func samplePositions(totalRows, reads int, seed int64) []int64 {
	rng := rand.New(rand.NewSource(seed))
	seen := make(map[int64]struct{}, reads)
	out := make([]int64, 0, reads)
	for len(out) < reads {
		pos := int64(rng.Intn(totalRows))
		if _, exists := seen[pos]; exists {
			continue
		}
		seen[pos] = struct{}{}
		out = append(out, pos)
	}
	slices.Sort(out)
	return out
}

// idsForPositions converts logical sample positions into real IDs in a stable order.
// Takes the ordinal positions (e.g., row 5, row 42) and looks up the actual ID strings
// that were generated and stored for those positions during insert.
func idsForPositions(positions []int64, mapped map[int64]string) ([]string, error) {
	ids := make([]string, 0, len(positions))
	for _, pos := range positions {
		id, ok := mapped[pos]
		if !ok {
			return nil, fmt.Errorf("missing sampled id for ordinal %d", pos)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// deterministicPayload keeps payload bytes identical across strategies for the
// same logical row ordinal without storing a giant fixture in memory.
// Generates consistent "fake" data based on row number, so storage and row size
// are identical for all strategies (fair comparison).
func deterministicPayload(size int, ordinal int64) []byte {
	payload := make([]byte, size)
	x := uint64(ordinal) + 0x9E3779B97F4A7C15
	for i := range payload {
		x ^= x >> 12
		x ^= x << 25
		x ^= x >> 27
		payload[i] = byte((x * 2685821657736338717) >> 56)
	}
	return payload
}

// strategyDescription feeds readable labels into reports.
func strategyDescription(strategy string) string {
	switch strategy {
	case "uuid_v4":
		return "native PostgreSQL uuid populated with random UUID v4 values"
	case "uuid_v7":
		return "native PostgreSQL uuid populated with time-ordered UUID v7 values"
	case "mac_ts":
		return "custom sortable 128-bit timestamp+node+sequence identifier encoded into PostgreSQL uuid"
	default:
		return strategy
	}
}

// analyzeMode records whether ANALYZE or VACUUM ANALYZE was used after load.
func analyzeMode(vacuum bool) string {
	if vacuum {
		return "vacuum analyze"
	}
	return "analyze"
}

// percentile is used for insert-batch and point-read latency summaries.
func percentile(values []time.Duration, p float64) time.Duration {
	if len(values) == 0 {
		return 0
	}
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	index := int(math.Ceil(float64(len(sorted))*p)) - 1
	if index < 0 {
		index = 0
	}
	if index >= len(sorted) {
		index = len(sorted) - 1
	}
	return sorted[index]
}

func minDuration(values []time.Duration) time.Duration {
	if len(values) == 0 {
		return 0
	}
	out := values[0]
	for _, value := range values[1:] {
		if value < out {
			out = value
		}
	}
	return out
}

func maxDuration(values []time.Duration) time.Duration {
	if len(values) == 0 {
		return 0
	}
	out := values[0]
	for _, value := range values[1:] {
		if value > out {
			out = value
		}
	}
	return out
}

func durationMS(value time.Duration) float64 {
	return float64(value) / float64(time.Millisecond)
}

// collectEnvironment gathers metadata that helps interpret local benchmark results.
func collectEnvironment() Environment {
	return Environment{
		GoVersion:     runtime.Version(),
		CPU:           cpuInfo(),
		Memory:        memoryInfo(),
		DockerVersion: dockerVersion(),
		OS:            runtime.GOOS,
		Arch:          runtime.GOARCH,
	}
}

// cpuInfo and memoryInfo prefer /proc so the benchmark can report useful host context
// without needing extra dependencies.
func cpuInfo() string {
	if data, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		lines := strings.Split(string(data), "\n")
		model := ""
		count := 0
		for _, line := range lines {
			if strings.HasPrefix(line, "model name") && model == "" {
				parts := strings.SplitN(line, ":", 2)
				if len(parts) == 2 {
					model = strings.TrimSpace(parts[1])
				}
			}
			if strings.HasPrefix(line, "processor") {
				count++
			}
		}
		if model != "" {
			return fmt.Sprintf("%s (%d cores visible)", model, count)
		}
	}
	return fmt.Sprintf("%d logical CPUs", runtime.NumCPU())
}

func memoryInfo() string {
	if data, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "MemTotal:") {
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					kb, parseErr := strconv.ParseInt(fields[1], 10, 64)
					if parseErr == nil {
						return fmt.Sprintf("%.2f GiB total", float64(kb)/1024/1024)
					}
				}
			}
		}
	}
	return "unavailable"
}

// dockerVersion is best-effort because some environments do not expose the docker CLI.
func dockerVersion() string {
	output, err := exec.Command("docker", "version", "--format", "{{.Server.Version}}").Output()
	if err != nil {
		return "unavailable"
	}
	return strings.TrimSpace(string(output))
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
