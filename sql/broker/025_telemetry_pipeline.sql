-- PostgreSQL only. Drain both stages before disabling TP_TELEMETRY_PIPELINE.
CREATE TABLE IF NOT EXISTS broker_telemetry_batches (
 id bigserial PRIMARY KEY,
 enqueued_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 points bytea NOT NULL,
 point_count integer NOT NULL CHECK(point_count>0),
 history_done boolean NOT NULL DEFAULT false
);
CREATE INDEX IF NOT EXISTS broker_telemetry_batches_stage ON broker_telemetry_batches(history_done,id);
