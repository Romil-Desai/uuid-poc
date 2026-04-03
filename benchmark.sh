#!/bin/bash

# Benchmark configuration file for uuid-poc
# Run: ./benchmark.sh [quick|standard|full|warm|vacuum|cold]
# Or:  make up && ./benchmark.sh standard

set -e

CONFIG=${1:-standard}

case "$CONFIG" in
  quick)
    echo "Running QUICK benchmark (100K rows, 1 repetition)..."
    make bench ROWS=100000 BATCH_SIZE=1000 RANDOM_READS=100 REPETITIONS=1 PAYLOAD_BYTES=32
    ;;
  
  standard)
    echo "Running STANDARD benchmark (1M rows, 1 repetition)..."
    make bench ROWS=1000000 BATCH_SIZE=1000 RANDOM_READS=200 REPETITIONS=1 PAYLOAD_BYTES=32
    ;;
  
  full)
    echo "Running FULL benchmark (1M rows, 3 repetitions, 64-byte payload)..."
    make bench ROWS=1000000 BATCH_SIZE=1000 RANDOM_READS=200 REPETITIONS=3 PAYLOAD_BYTES=64
    ;;
  
  warm)
    echo "Running WARM CACHE benchmark (warm reads enabled)..."
    make bench ROWS=500000 BATCH_SIZE=1000 RANDOM_READS=150 REPETITIONS=2 PAYLOAD_BYTES=32
    go run ./cmd/bench \
      --rows 500000 \
      --batch-size 1000 \
      --random-reads 150 \
      --repetitions 2 \
      --payload-bytes 32 \
      --output-json results_warm.json \
      --output-csv results_warm.csv \
      --warm-cache
    ;;
  
  vacuum)
    echo "Running VACUUM ANALYZE benchmark (storage compaction enabled)..."
    go run ./cmd/bench \
      --rows 1000000 \
      --batch-size 1000 \
      --random-reads 200 \
      --repetitions 1 \
      --payload-bytes 32 \
      --output-json results_vacuum.json \
      --output-csv results_vacuum.csv \
      --vacuum-analyze
    ;;
  
  cold)
    echo "Running COLD READ benchmark (container restart before cold reads)..."
    go run ./cmd/bench \
      --rows 500000 \
      --batch-size 1000 \
      --random-reads 100 \
      --repetitions 2 \
      --payload-bytes 32 \
      --output-json results_cold.json \
      --output-csv results_cold.csv \
      --cold-read-restart \
      --restart-timeout 30s
    ;;
  
  help|--help|-h)
    echo "Benchmark Configuration Profiles"
    echo ""
    echo "Usage: ./benchmark.sh [profile]"
    echo ""
    echo "Profiles:"
    echo "  quick      - 100K rows, 1 rep (fast, ~10 sec)"
    echo "  standard   - 1M rows, 1 rep (normal, ~60 sec)"
    echo "  full       - 1M rows, 3 reps, 64-byte payload (thorough, ~3 min)"
    echo "  warm       - 500K rows with warm cache pre-load (cache testing)"
    echo "  vacuum     - 1M rows with VACUUM ANALYZE (storage fragmentation)"
    echo "  cold       - 500K rows with container restarts (cold cache testing)"
    echo ""
    echo "Examples:"
    echo "  ./benchmark.sh quick        # Fast test"
    echo "  ./benchmark.sh standard     # Default test"
    echo "  ./benchmark.sh full         # Comprehensive test"
    echo ""
    echo "Setup first:"
    echo "  make up                     # Start PostgreSQL containers"
    echo "  make reset                  # Full reset (clear data)"
    echo ""
    ;;
  
  *)
    echo "Unknown profile: $CONFIG"
    echo "Use: ./benchmark.sh help"
    exit 1
    ;;
esac

echo ""
echo "✓ Benchmark complete. Check results.json and results.csv"
