-- Only retain active and exceptional rows in the health indexes.
-- On a busy existing installation, prebuild these indexes CONCURRENTLY
-- outside a transaction before applying the numbered migration.
CREATE INDEX IF NOT EXISTS broker_receipt_health_idx
    ON broker_ingress_receipts (state, created_at)
    WHERE state IN ('pending','dead');
CREATE INDEX IF NOT EXISTS broker_effect_health_idx
    ON broker_ingress_effects (state, created_at)
    WHERE effect_kind='automation' AND state IN ('pending','dispatching','failed','unknown');
