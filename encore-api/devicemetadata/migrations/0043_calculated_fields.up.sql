-- The four-kind model replacement API never writes this projection. A draft
-- leaves its last publication (including the exact target set) intact.
CREATE TABLE calculated_fields (
    tenant_id UUID NOT NULL,
    model_id UUID NOT NULL,
    key TEXT NOT NULL,
    revision BIGINT NOT NULL CHECK (revision > 0),
    draft_revision BIGINT NOT NULL,
    published_revision BIGINT NOT NULL,
    definition JSONB NOT NULL,
    device_ids UUID[] NOT NULL,
    published BOOLEAN NOT NULL,
    active_definition JSONB,
    active_device_ids UUID[] NOT NULL DEFAULT '{}',
    active_published_revision BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (tenant_id, model_id, key),
    FOREIGN KEY (tenant_id, model_id) REFERENCES thing_models (tenant_id, id),
    CHECK ((active_definition IS NULL AND active_published_revision = 0 AND cardinality(active_device_ids) = 0)
        OR (active_definition IS NOT NULL AND active_published_revision > 0 AND cardinality(active_device_ids) > 0))
);

-- Keep the command and the exact result together for retries and revision audit.
CREATE TABLE calculated_field_receipts (
    tenant_id UUID NOT NULL,
    subject_id TEXT NOT NULL,
    request_id TEXT NOT NULL,
    command JSONB NOT NULL,
    result JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, subject_id, request_id)
);

CREATE TRIGGER trg_tenant_id_immutable BEFORE UPDATE OF tenant_id ON calculated_fields
    FOR EACH ROW EXECUTE FUNCTION reject_tenant_id_reassignment();

CREATE TRIGGER trg_tenant_id_immutable BEFORE UPDATE OF tenant_id ON calculated_field_receipts
    FOR EACH ROW EXECUTE FUNCTION reject_tenant_id_reassignment();
