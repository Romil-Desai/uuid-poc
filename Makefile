GO ?= go
DOCKER_COMPOSE ?= docker compose
ROWS ?= 1000000
BATCH_SIZE ?= 1000
RANDOM_READS ?= 200
REPETITIONS ?= 1
PAYLOAD_BYTES ?= 32
OUTPUT_DIR ?= runs

.PHONY: up down reset bench fmt build

up:
	$(DOCKER_COMPOSE) up -d

down:
	$(DOCKER_COMPOSE) down

reset:
	$(DOCKER_COMPOSE) down -v
	$(DOCKER_COMPOSE) up -d

bench:
	$(GO) run ./cmd/bench \
		--rows $(ROWS) \
		--batch-size $(BATCH_SIZE) \
		--random-reads $(RANDOM_READS) \
		--repetitions $(REPETITIONS) \
		--payload-bytes $(PAYLOAD_BYTES) \
		--output-dir $(OUTPUT_DIR) \
		--output-json results.json \
		--output-csv results.csv

fmt:
	$(GO) fmt ./...

build:
	$(GO) build ./...
