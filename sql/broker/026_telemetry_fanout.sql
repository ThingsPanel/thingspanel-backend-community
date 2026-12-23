-- Payload is held only by immutable broker_ingress_receipts.
CREATE TABLE IF NOT EXISTS broker_telemetry_fanout (
 id bigserial PRIMARY KEY, tenant_id text NOT NULL, broker_cell text NOT NULL,
 receipt_ids uuid[] NOT NULL CHECK(cardinality(receipt_ids) BETWEEN 1 AND 768),
 point_count int NOT NULL CHECK(point_count>0), payload_bytes bigint NOT NULL,
 queued_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 history_at timestamptz, automation_at timestamptz,
 fenced int NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS broker_fanout_history ON broker_telemetry_fanout(id) WHERE history_at IS NULL;
CREATE INDEX IF NOT EXISTS broker_fanout_automation ON broker_telemetry_fanout(broker_cell,id) WHERE automation_at IS NULL;
