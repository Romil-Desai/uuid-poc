package reporting

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"uuid-poc/internal/benchmark"
)

// High-level read order for this file:
// 1. RenderConsole: what the user sees in the terminal.
// 2. WriteJSON / WriteCSV: machine-readable output.
// 3. summarize: how detailed run data is reduced into comparison rows.

// summaryRow is the compact cross-strategy view used for console and CSV output.
type summaryRow struct {
	Strategy         string
	WriteTimeMS      float64
	RowsPerSec       float64
	TableSizeBytes   int64
	IndexSizeBytes   int64
	TotalSizeBytes   int64
	RandomSingleWarm float64
	RandomINWarm     float64
	SeqWarm          float64
	OrderedWarm      float64
	RandomSingleCold float64
	RandomINCold     float64
	SeqCold          float64
	OrderedCold      float64
	BulkByIDStep1    float64
	BulkByIDStep3    float64
	BulkByIDTotal    float64
	BulkByIDRowsSec  float64
	BulkByCTStep1    float64
	BulkByCTStep3    float64
	BulkByCTTotal    float64
	BulkByCTRowsSec  float64
	PrimaryKeyIndex  string
}

// RenderConsole turns the detailed JSON-style result into a readable terminal summary.
func RenderConsole(results benchmark.Results) string {
	var builder strings.Builder

	builder.WriteString("Environment\n")
	builder.WriteString(fmt.Sprintf("  PostgreSQL: %s\n", emptyIf(results.Environment.PostgresVersion, "unavailable")))
	builder.WriteString(fmt.Sprintf("  Go: %s\n", emptyIf(results.Environment.GoVersion, "unavailable")))
	builder.WriteString(fmt.Sprintf("  CPU: %s\n", emptyIf(results.Environment.CPU, "unavailable")))
	builder.WriteString(fmt.Sprintf("  RAM: %s\n", emptyIf(results.Environment.Memory, "unavailable")))
	builder.WriteString(fmt.Sprintf("  Docker: %s\n", emptyIf(results.Environment.DockerVersion, "unavailable")))
	builder.WriteString(fmt.Sprintf("  Strategy order: %s\n\n", strings.Join(results.StrategyOrder, ", ")))

	rows := summarize(results)
	if results.Config.ReadMode == "bulk" {
		builder.WriteString("Bulk Read Summary\n")
		builder.WriteString("Strategy | Write Time | Rows/sec | Table Size | Index Size | Total Size | IDs by PK | Batch Fetch by PK | Total by PK | IDs by created_at | Batch Fetch by created_at | Total by created_at\n")
		builder.WriteString("---------|------------|----------|------------|------------|------------|-----------|-------------------|-------------|-------------------|---------------------------|--------------------\n")
		for _, row := range rows {
			builder.WriteString(fmt.Sprintf(
				"%s | %s | %.0f | %s | %s | %s | %s | %s | %s | %s | %s | %s\n",
				row.Strategy,
				formatMS(row.WriteTimeMS),
				row.RowsPerSec,
				formatBytes(row.TableSizeBytes),
				formatBytes(row.IndexSizeBytes),
				formatBytes(row.TotalSizeBytes),
				formatMS(row.BulkByIDStep1),
				formatMS(row.BulkByIDStep3),
				formatMS(row.BulkByIDTotal),
				formatMS(row.BulkByCTStep1),
				formatMS(row.BulkByCTStep3),
				formatMS(row.BulkByCTTotal),
			))
		}
	} else {
		builder.WriteString("Warm Summary\n")
		builder.WriteString("Strategy | Write Time | Rows/sec | Table Size | Index Size | Total Size | Random (single) | Random (IN) | Seq Scan | Ordered Scan\n")
		builder.WriteString("---------|------------|----------|------------|------------|------------|-----------------|-------------|----------|-------------\n")
		for _, row := range rows {
			builder.WriteString(fmt.Sprintf(
				"%s | %s | %.0f | %s | %s | %s | %s | %s | %s | %s\n",
				row.Strategy,
				formatMS(row.WriteTimeMS),
				row.RowsPerSec,
				formatBytes(row.TableSizeBytes),
				formatBytes(row.IndexSizeBytes),
				formatBytes(row.TotalSizeBytes),
				formatMS(row.RandomSingleWarm),
				formatMS(row.RandomINWarm),
				formatMS(row.SeqWarm),
				formatMS(row.OrderedWarm),
			))
		}

		builder.WriteString("\nCold-ish Reads\n")
		builder.WriteString("Strategy | Random (single) | Random (IN) | Seq Scan | Ordered Scan\n")
		builder.WriteString("---------|-----------------|-------------|----------|-------------\n")
		for _, row := range rows {
			builder.WriteString(fmt.Sprintf(
				"%s | %s | %s | %s | %s\n",
				row.Strategy,
				formatMS(row.RandomSingleCold),
				formatMS(row.RandomINCold),
				formatMS(row.SeqCold),
				formatMS(row.OrderedCold),
			))
		}
	}

	if len(results.Notes) > 0 {
		builder.WriteString("\nNotes\n")
		for _, note := range results.Notes {
			builder.WriteString("  - " + note + "\n")
		}
	}

	builder.WriteString("\nInterpretation\n")
	builder.WriteString("  - UUID v4 models random insert locality.\n")
	builder.WriteString("  - UUID v7 models time-ordered inserts using native PostgreSQL uuid.\n")
	builder.WriteString("  - MAC+timestamp is a custom sortable 128-bit identifier stored in uuid.\n")
	builder.WriteString("  - Ordered identifiers usually improve B-tree locality.\n")
	builder.WriteString("  - Cold-ish results come from container restarts and are not guaranteed to be truly cold at the OS cache level.\n")

	return builder.String()
}

// WriteJSON preserves the raw benchmark structure for later analysis.
func WriteJSON(path string, results benchmark.Results) error {
	if path == "" {
		return nil
	}
	data, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// WriteCSV emits one summary row per strategy for spreadsheet-friendly comparison.
func WriteCSV(path string, results benchmark.Results) error {
	if path == "" {
		return nil
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()

	writer := csv.NewWriter(file)
	defer writer.Flush()

	header := []string{
		"strategy",
		"write_time_ms",
		"rows_per_sec",
		"table_size_bytes",
		"index_size_bytes",
		"total_size_bytes",
		"random_single_warm_ms",
		"random_in_warm_ms",
		"seq_warm_ms",
		"ordered_warm_ms",
		"random_single_cold_ms",
		"random_in_cold_ms",
		"seq_cold_ms",
		"ordered_cold_ms",
		"bulk_by_id_step1_ms",
		"bulk_by_id_step3_ms",
		"bulk_by_id_total_ms",
		"bulk_by_id_rows_per_sec",
		"bulk_by_created_at_step1_ms",
		"bulk_by_created_at_step3_ms",
		"bulk_by_created_at_total_ms",
		"bulk_by_created_at_rows_per_sec",
		"primary_key_index",
	}
	if err := writer.Write(header); err != nil {
		return err
	}

	for _, row := range summarize(results) {
		record := []string{
			row.Strategy,
			fmt.Sprintf("%.3f", row.WriteTimeMS),
			fmt.Sprintf("%.3f", row.RowsPerSec),
			fmt.Sprintf("%d", row.TableSizeBytes),
			fmt.Sprintf("%d", row.IndexSizeBytes),
			fmt.Sprintf("%d", row.TotalSizeBytes),
			fmt.Sprintf("%.3f", row.RandomSingleWarm),
			fmt.Sprintf("%.3f", row.RandomINWarm),
			fmt.Sprintf("%.3f", row.SeqWarm),
			fmt.Sprintf("%.3f", row.OrderedWarm),
			fmt.Sprintf("%.3f", row.RandomSingleCold),
			fmt.Sprintf("%.3f", row.RandomINCold),
			fmt.Sprintf("%.3f", row.SeqCold),
			fmt.Sprintf("%.3f", row.OrderedCold),
			fmt.Sprintf("%.3f", row.BulkByIDStep1),
			fmt.Sprintf("%.3f", row.BulkByIDStep3),
			fmt.Sprintf("%.3f", row.BulkByIDTotal),
			fmt.Sprintf("%.3f", row.BulkByIDRowsSec),
			fmt.Sprintf("%.3f", row.BulkByCTStep1),
			fmt.Sprintf("%.3f", row.BulkByCTStep3),
			fmt.Sprintf("%.3f", row.BulkByCTTotal),
			fmt.Sprintf("%.3f", row.BulkByCTRowsSec),
			row.PrimaryKeyIndex,
		}
		if err := writer.Write(record); err != nil {
			return err
		}
	}
	return writer.Error()
}

// summarize reduces detailed per-run data into the comparison metrics shown to humans.
func summarize(results benchmark.Results) []summaryRow {
	rows := make([]summaryRow, 0, len(results.Strategies))
	for _, strategy := range results.Strategies {
		row := summaryRow{
			Strategy:         strategy.Strategy,
			WriteTimeMS:      averageWrite(strategy.WriteRuns),
			RowsPerSec:       averageRowsPerSec(strategy.WriteRuns),
			TableSizeBytes:   averageInt64Storage(strategy.StorageRuns, func(run benchmark.StorageRun) int64 { return run.TableSizeBytes }),
			IndexSizeBytes:   averageInt64Storage(strategy.StorageRuns, func(run benchmark.StorageRun) int64 { return run.IndexSizeBytes }),
			TotalSizeBytes:   averageInt64Storage(strategy.StorageRuns, func(run benchmark.StorageRun) int64 { return run.TotalSizeBytes }),
			RandomSingleWarm: averageLatency(strategy.RandomSingleWarmRuns),
			RandomINWarm:     averageLatency(strategy.RandomINWarmRuns),
			SeqWarm:          averageScan(strategy.SeqWarmRuns),
			OrderedWarm:      averageScan(strategy.OrderedWarmRuns),
			RandomSingleCold: averageLatency(strategy.RandomSingleColdRuns),
			RandomINCold:     averageLatency(strategy.RandomINColdRuns),
			SeqCold:          averageScan(strategy.SeqColdRuns),
			OrderedCold:      averageScan(strategy.OrderedColdRuns),
			BulkByIDStep1:    averageBulk(strategy.BulkByIDRuns, func(run benchmark.BulkReadRun) float64 { return run.Step1MS }),
			BulkByIDStep3:    averageBulk(strategy.BulkByIDRuns, func(run benchmark.BulkReadRun) float64 { return run.Step3MS }),
			BulkByIDTotal:    averageBulk(strategy.BulkByIDRuns, func(run benchmark.BulkReadRun) float64 { return run.TotalMS }),
			BulkByIDRowsSec:  averageBulk(strategy.BulkByIDRuns, func(run benchmark.BulkReadRun) float64 { return run.RowsPerSec }),
			BulkByCTStep1:    averageBulk(strategy.BulkByCreatedAtRuns, func(run benchmark.BulkReadRun) float64 { return run.Step1MS }),
			BulkByCTStep3:    averageBulk(strategy.BulkByCreatedAtRuns, func(run benchmark.BulkReadRun) float64 { return run.Step3MS }),
			BulkByCTTotal:    averageBulk(strategy.BulkByCreatedAtRuns, func(run benchmark.BulkReadRun) float64 { return run.TotalMS }),
			BulkByCTRowsSec:  averageBulk(strategy.BulkByCreatedAtRuns, func(run benchmark.BulkReadRun) float64 { return run.RowsPerSec }),
			PrimaryKeyIndex:  strategy.PrimaryKeyIndex,
		}
		rows = append(rows, row)
	}
	return rows
}

func averageWrite(values []benchmark.WriteRun) float64 {
	if len(values) == 0 {
		return 0
	}
	var sum float64
	for _, value := range values {
		sum += value.TotalMS
	}
	return sum / float64(len(values))
}

func averageRowsPerSec(values []benchmark.WriteRun) float64 {
	if len(values) == 0 {
		return 0
	}
	var sum float64
	for _, value := range values {
		sum += value.RowsPerSec
	}
	return sum / float64(len(values))
}

func averageLatency(values []benchmark.LatencyRun) float64 {
	if len(values) == 0 {
		return 0
	}
	var sum float64
	for _, value := range values {
		sum += value.TotalMS
	}
	return sum / float64(len(values))
}

func averageScan(values []benchmark.ScanRun) float64 {
	if len(values) == 0 {
		return 0
	}
	var sum float64
	for _, value := range values {
		sum += value.TotalMS
	}
	return sum / float64(len(values))
}

func averageBulk(values []benchmark.BulkReadRun, field func(benchmark.BulkReadRun) float64) float64 {
	if len(values) == 0 {
		return 0
	}
	var sum float64
	for _, value := range values {
		sum += field(value)
	}
	return sum / float64(len(values))
}

func averageInt64Storage(values []benchmark.StorageRun, field func(benchmark.StorageRun) int64) int64 {
	if len(values) == 0 {
		return 0
	}
	var sum int64
	for _, value := range values {
		sum += field(value)
	}
	return sum / int64(len(values))
}

func formatBytes(value int64) string {
	if value == 0 {
		return "n/a"
	}
	const unit = 1024
	if value < unit {
		return fmt.Sprintf("%d B", value)
	}
	div, exp := int64(unit), 0
	for n := value / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.2f %ciB", float64(value)/float64(div), "KMGTPE"[exp])
}

func formatMS(value float64) string {
	if value == 0 {
		return "n/a"
	}
	if value >= 1000 {
		return fmt.Sprintf("%.2fs", value/1000)
	}
	return fmt.Sprintf("%.2fms", value)
}

func emptyIf(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
