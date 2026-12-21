-- Drafts and old projections are not evidence of publication.
CREATE TABLE notification_policy_publications (
    tenant_id TEXT NOT NULL,
    group_id TEXT NOT NULL,
    version BIGINT NOT NULL CHECK (version > 0),
    group_revision BIGINT NOT NULL,
    published BOOLEAN NOT NULL,
    event_type TEXT NOT NULL CHECK (event_type IN ('', 'alarm', 'direct')),
    effective_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (tenant_id, group_id, version),
    FOREIGN KEY (tenant_id, group_id, group_revision)
        REFERENCES notification_group_revisions(tenant_id, group_id, revision)
);

CREATE TABLE notification_policy_defaults (
    tenant_id TEXT NOT NULL,
    version BIGINT NOT NULL CHECK (version > 0),
    group_id TEXT,
    effective_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (tenant_id, version),
    FOREIGN KEY (tenant_id, group_id) REFERENCES notification_groups(tenant_id, id)
);

CREATE TRIGGER notification_policy_publication_immutable
    BEFORE UPDATE OR DELETE ON notification_policy_publications
    FOR EACH ROW EXECUTE FUNCTION notification_reject_immutable_change();
CREATE TRIGGER notification_policy_default_immutable
    BEFORE UPDATE OR DELETE ON notification_policy_defaults
    FOR EACH ROW EXECUTE FUNCTION notification_reject_immutable_change();

-- Check all current accounts and grants without decrypting the recipient list.
CREATE VIEW notification_policy_ready_revisions AS
SELECT b.tenant_id, b.group_id, b.group_revision
FROM notification_group_bindings b
LEFT JOIN notification_instances i
    ON i.tenant_id=b.tenant_id AND i.id=b.instance_id AND i.enabled
LEFT JOIN notification_instance_configs c
    ON c.tenant_id=i.tenant_id AND c.instance_id=i.id AND c.config_version=i.current_config_version AND c.enabled
LEFT JOIN notification_plugin_registrations p
    ON p.id=c.plugin_registration_id AND p.enabled AND p.archived_at IS NULL
LEFT JOIN notification_plugin_grants g
    ON g.tenant_id=b.tenant_id AND g.registration_id=p.id AND g.enabled
GROUP BY b.tenant_id, b.group_id, b.group_revision
HAVING bool_and(g.registration_id IS NOT NULL);

ALTER TABLE notification_requests ADD COLUMN recipient_issues JSONB NOT NULL DEFAULT '[]'::jsonb
    CHECK (jsonb_typeof(recipient_issues)='array');
