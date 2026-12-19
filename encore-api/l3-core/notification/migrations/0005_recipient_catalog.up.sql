CREATE TABLE notification_contacts (
    tenant_id text NOT NULL,
    id text NOT NULL,
    version bigint NOT NULL CHECK (version > 0),
    enabled boolean NOT NULL,
    protected_contact bytea NOT NULL,
    PRIMARY KEY (tenant_id, id)
);
CREATE TABLE notification_recipient_groups (
    tenant_id text NOT NULL,
    id text NOT NULL,
    version bigint NOT NULL CHECK (version > 0),
    name text NOT NULL,
    members jsonb NOT NULL CHECK (jsonb_typeof(members)='array' AND jsonb_array_length(members)>0),
    PRIMARY KEY (tenant_id, id)
);
-- Audit and idempotency are committed with the mutation; responses contain masked addresses only.
CREATE TABLE notification_recipient_audit (
    tenant_id text NOT NULL,
    actor_id text NOT NULL,
    key_hash text NOT NULL,
    digest text NOT NULL,
    operation text NOT NULL,
    resource_id text NOT NULL,
    version bigint NOT NULL,
    response jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, actor_id, key_hash)
);
