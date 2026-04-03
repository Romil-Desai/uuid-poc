package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// High-level read order for this file:
// 1. Target / DefaultTargets: shows the three isolated PostgreSQL instances.
// 2. Connect / WaitForReady: shared pool and readiness behavior.
// 3. ResetSchema / InsertBatch / Analyze: write-path behavior.
// 4. QueryStorageMetrics: size measurement behavior.
// 5. PointSelect / INSelect / SequentialScan: read benchmark behavior.
//
// This file is the database boundary for the benchmark. If you want to verify
// fairness at the SQL and connection level, this is the main file to inspect.

// schemaSQL is kept inline so table setup stays identical across all three targets.
const schemaSQL = `
CREATE TABLE IF NOT EXISTS benchmark_items (
    id uuid PRIMARY KEY,
    payload bytea NOT NULL,
    created_at timestamptz NOT NULL,
    ordinal bigint NOT NULL
);`

// Target describes one isolated PostgreSQL instance in the benchmark matrix.
type Target struct {
	// Strategy is the benchmark label tied to this database instance.
	Strategy string
	// Service is the docker-compose service name used for restarts and identification.
	Service string
	// Host is the hostname used by the Go benchmark runner.
	Host string
	// Port is the PostgreSQL port exposed to the runner.
	Port int
	// User is the PostgreSQL username.
	User string
	// Password is the PostgreSQL password.
	Password string
	// DBName is the benchmark database name inside the container.
	DBName string
}

func (t Target) DSN() string {
	return fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=disable", t.User, t.Password, t.Host, t.Port, t.DBName)
}

// DefaultTargets returns the three fixed benchmark databases with matching config.
func DefaultTargets() []Target {
	return []Target{
		{
			Strategy: "uuid_v4",
			Service:  "postgres_uuid_v4",
			Host:     "127.0.0.1",
			Port:     5544,
			User:     "bench",
			Password: "bench",
			DBName:   "bench_uuid_v4",
		},
		{
			Strategy: "uuid_v7",
			Service:  "postgres_uuid_v7",
			Host:     "127.0.0.1",
			Port:     5545,
			User:     "bench",
			Password: "bench",
			DBName:   "bench_uuid_v7",
		},
		{
			Strategy: "mac_ts",
			Service:  "postgres_mac_ts",
			Host:     "127.0.0.1",
			Port:     5546,
			User:     "bench",
			Password: "bench",
			DBName:   "bench_mac_ts",
		},
	}
}

// Row is the Go-side insert payload used by every strategy.
type Row struct {
	// ID is the generated primary-key value encoded for PostgreSQL uuid storage.
	ID string
	// Payload is the deterministic benchmark payload stored in the row.
	Payload []byte
	// CreatedAt is a deterministic timestamp attached to the row.
	CreatedAt time.Time
	// Ordinal is the logical row position used for fair shared sampling.
	Ordinal int64
}

// StorageMetrics groups the mandatory PostgreSQL relation-size measurements.
type StorageMetrics struct {
	// TableSizeBytes is pg_relation_size for the table heap.
	TableSizeBytes int64 `json:"table_size_bytes"`
	// IndexSizeBytes is pg_indexes_size for all indexes on the table.
	IndexSizeBytes int64 `json:"index_size_bytes"`
	// TotalSizeBytes is pg_total_relation_size for the full relation footprint.
	TotalSizeBytes int64 `json:"total_size_bytes"`
	// BytesPerRow is an approximate total-size-per-row calculation.
	BytesPerRow float64 `json:"bytes_per_row"`
	// IndexName is the primary-key index name.
	IndexName string `json:"index_name"`
	// IndexDef is the primary-key index definition text.
	IndexDef string `json:"index_definition"`
	// IndexType is the PostgreSQL index method, expected to be btree.
	IndexType string `json:"index_type"`
}

// --- Connection and setup flow ---

// Connect applies one shared pgxpool configuration so pool behavior stays fair.
func Connect(ctx context.Context, target Target, maxConns int32) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(target.DSN())
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = maxConns
	cfg.MinConns = 1
	cfg.MaxConnLifetime = 30 * time.Minute
	cfg.MaxConnIdleTime = 5 * time.Minute
	cfg.HealthCheckPeriod = 30 * time.Second

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}

// WaitForReady hides startup/restart polling so callers can treat container
// readiness the same during initial boot and cold-ish restart phases.
func WaitForReady(ctx context.Context, target Target, maxConns int32, timeout time.Duration) (*pgxpool.Pool, error) {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		pool, err := Connect(ctx, target, maxConns)
		if err == nil {
			return pool, nil
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return nil, fmt.Errorf("database %s did not become ready: %w", target.Service, lastErr)
}

// EnsureSchema creates the shared benchmark table if it does not exist yet.
func EnsureSchema(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, schemaSQL)
	return err
}

// ResetSchema gives each load run a clean table so repeated runs are comparable.
func ResetSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if _, err := pool.Exec(ctx, `DROP TABLE IF EXISTS benchmark_items`); err != nil {
		return err
	}
	return EnsureSchema(ctx, pool)
}

// CountRows validates that the expected dataset is present before read phases.
func CountRows(ctx context.Context, pool *pgxpool.Pool) (int, error) {
	var count int
	err := pool.QueryRow(ctx, `SELECT count(*) FROM benchmark_items`).Scan(&count)
	return count, err
}

// --- Write benchmark path ---

// InsertBatch uses the same explicit transaction + pgx batch pattern for all
// strategies so insert mechanics are held constant.
func InsertBatch(ctx context.Context, pool *pgxpool.Pool, rows []Row) error {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	batch := &pgx.Batch{}
	for _, row := range rows {
		batch.Queue(
			`INSERT INTO benchmark_items (id, payload, created_at, ordinal) VALUES ($1, $2, $3, $4)`,
			row.ID, row.Payload, row.CreatedAt, row.Ordinal,
		)
	}

	results := tx.SendBatch(ctx, batch)
	if err := results.Close(); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Analyze refreshes planner stats after each load run.
func Analyze(ctx context.Context, pool *pgxpool.Pool, vacuum bool) error {
	if vacuum {
		_, err := pool.Exec(ctx, `VACUUM ANALYZE benchmark_items`)
		return err
	}
	_, err := pool.Exec(ctx, `ANALYZE benchmark_items`)
	return err
}

// --- Fair random-read sampling support ---

// FetchIDsByOrdinals maps pre-generated logical sample positions to actual IDs
// in a loaded table, which keeps random reads fair across strategies.
func FetchIDsByOrdinals(ctx context.Context, pool *pgxpool.Pool, ordinals []int64) (map[int64]string, error) {
	rows, err := pool.Query(ctx, `SELECT ordinal, id::text FROM benchmark_items WHERE ordinal = ANY($1)`, ordinals)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[int64]string, len(ordinals))
	for rows.Next() {
		var ordinal int64
		var id string
		if err := rows.Scan(&ordinal, &id); err != nil {
			return nil, err
		}
		out[ordinal] = id
	}
	return out, rows.Err()
}

// QueryPostgresVersion feeds environment metadata into the final report.
func QueryPostgresVersion(ctx context.Context, pool *pgxpool.Pool) (string, error) {
	var version string
	err := pool.QueryRow(ctx, `SHOW server_version`).Scan(&version)
	return version, err
}

// --- Storage benchmark path ---

// QueryStorageMetrics collects table, index, and total relation size plus the
// primary-key index definition required for the final comparison.
func QueryStorageMetrics(ctx context.Context, pool *pgxpool.Pool, rowCount int) (StorageMetrics, error) {
	var metrics StorageMetrics
	err := pool.QueryRow(ctx, `
SELECT
    pg_relation_size('benchmark_items'),
    pg_indexes_size('benchmark_items'),
    pg_total_relation_size('benchmark_items'),
    idx.indexname,
    idx.indexdef
FROM pg_indexes idx
WHERE idx.schemaname = current_schema()
  AND idx.tablename = 'benchmark_items'
  AND idx.indexname LIKE '%pkey'
LIMIT 1
`).Scan(
		&metrics.TableSizeBytes,
		&metrics.IndexSizeBytes,
		&metrics.TotalSizeBytes,
		&metrics.IndexName,
		&metrics.IndexDef,
	)
	if err != nil {
		return metrics, err
	}
	metrics.IndexType = "btree"
	if rowCount > 0 {
		metrics.BytesPerRow = float64(metrics.TotalSizeBytes) / float64(rowCount)
	}
	return metrics, nil
}

// --- Read benchmark path ---

// PointSelect measures one primary-key lookup.
func PointSelect(ctx context.Context, pool *pgxpool.Pool, id string) error {
	var payload []byte
	var createdAt time.Time
	var ordinal int64
	return pool.QueryRow(ctx,
		`SELECT payload, created_at, ordinal FROM benchmark_items WHERE id = $1`,
		id,
	).Scan(&payload, &createdAt, &ordinal)
}

// INSelect measures the batched primary-key lookup variant using one SQL query.
func INSelect(ctx context.Context, pool *pgxpool.Pool, ids []string) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	sql, args := buildFullRowInQuery(ids)
	rows, err := pool.Query(ctx, sql, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	count := 0
	for rows.Next() {
		var id string
		var payload []byte
		var createdAt time.Time
		var ordinal int64
		if err := rows.Scan(&id, &payload, &createdAt, &ordinal); err != nil {
			return count, err
		}
		count++
	}
	return count, rows.Err()
}

// FetchIDsOrdered streams all IDs in the requested logical order into memory so
// the benchmark can replay application-style batch fetches deterministically.
func FetchIDsOrdered(ctx context.Context, pool *pgxpool.Pool, orderBy string) ([]string, error) {
	query := `SELECT id::text FROM benchmark_items ORDER BY id`
	if orderBy == "created_at" {
		query = `SELECT id::text FROM benchmark_items ORDER BY created_at, id`
	}
	rows, err := pool.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	ids := make([]string, 0, 1024)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// FetchFullRowsByIDs fetches complete rows for one application-style ID batch.
func FetchFullRowsByIDs(ctx context.Context, pool *pgxpool.Pool, ids []string) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	sql, args := buildBulkFetchQuery(ids)
	rows, err := pool.Query(ctx, sql, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	count := 0
	for rows.Next() {
		var id string
		var payload []byte
		var createdAt time.Time
		if err := rows.Scan(&id, &payload, &createdAt); err != nil {
			return count, err
		}
		count++
	}
	return count, rows.Err()
}

// SequentialScan streams the entire table, optionally ordered by the primary key.
func SequentialScan(ctx context.Context, pool *pgxpool.Pool, ordered bool) (int, error) {
	query := `SELECT id::text, payload, created_at, ordinal FROM benchmark_items`
	if ordered {
		query += ` ORDER BY id`
	}
	rows, err := pool.Query(ctx, query)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	count := 0
	for rows.Next() {
		var id string
		var payload []byte
		var createdAt time.Time
		var ordinal int64
		if err := rows.Scan(&id, &payload, &createdAt, &ordinal); err != nil {
			return count, err
		}
		count++
	}
	return count, rows.Err()
}

// buildFullRowInQuery keeps the random-read SQL generation in one place.
func buildFullRowInQuery(ids []string) (string, []any) {
	sql := `SELECT id::text, payload, created_at, ordinal FROM benchmark_items WHERE id IN (`
	args := make([]any, 0, len(ids))
	for i, id := range ids {
		if i > 0 {
			sql += `, `
		}
		sql += fmt.Sprintf("$%d", i+1)
		args = append(args, id)
	}
	sql += `)`
	return sql, args
}

// buildBulkFetchQuery is the application-style second step of the new bulk read mode.
func buildBulkFetchQuery(ids []string) (string, []any) {
	sql := `SELECT id::text, payload, created_at FROM benchmark_items WHERE id IN (`
	args := make([]any, 0, len(ids))
	for i, id := range ids {
		if i > 0 {
			sql += `, `
		}
		sql += fmt.Sprintf("$%d", i+1)
		args = append(args, id)
	}
	sql += `)`
	return sql, args
}
