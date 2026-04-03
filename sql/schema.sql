CREATE TABLE IF NOT EXISTS benchmark_items (
    id uuid PRIMARY KEY,
    payload bytea NOT NULL,
    created_at timestamptz NOT NULL,
    ordinal bigint NOT NULL
);
