-- Save only the scope and operation. Membership and permissions are rechecked
-- on every read, without writing a synthetic device or raw telemetry.
CREATE TABLE calculated_group_fields (
    tenant_id UUID NOT NULL,
    group_id UUID NOT NULL,
    name VARCHAR(128) NOT NULL CHECK (length(btrim(name)) > 0),
    include_descendants BOOLEAN NOT NULL,
    model_id UUID NOT NULL,
    key TEXT NOT NULL,
    method TEXT NOT NULL CHECK (method IN ('sum','avg','min','max','count')),
    created_by VARCHAR(128) NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, group_id, name),
    FOREIGN KEY (tenant_id, group_id) REFERENCES device_groups (tenant_id, id),
    FOREIGN KEY (tenant_id, model_id, key) REFERENCES calculated_fields (tenant_id, model_id, key)
);

CREATE TRIGGER trg_tenant_id_immutable BEFORE UPDATE OF tenant_id ON calculated_group_fields
    FOR EACH ROW EXECUTE FUNCTION reject_tenant_id_reassignment();
