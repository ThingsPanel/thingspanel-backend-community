-- REVIEW ONLY; not registered in any migration runner.
CREATE TABLE public.service_access_credential_grants (
    grant_sha256 char(64) PRIMARY KEY,
    access_id varchar(36) NOT NULL,
    tenant_id varchar(36) NOT NULL,
    service_plugin_id varchar(36) NOT NULL,
    service_identifier varchar(100) NOT NULL,
    kind varchar(32) NOT NULL CHECK(kind IN ('hap_ip_v1','netatmo_oauth_v1')),
    instance_id varchar(64) NOT NULL REFERENCES public.plugin_runtime_identities(instance_id) ON DELETE CASCADE,
    plugin_instance varchar(128) NOT NULL,
    generation bigint NOT NULL CHECK(generation > 0),
    credential_revision bigint NOT NULL CHECK(credential_revision > 0),
    operation varchar(16) NOT NULL CHECK(operation IN ('discover','read')),
    issued_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL CHECK(expires_at > issued_at AND expires_at <= issued_at + INTERVAL '30 seconds'),
    issuer_user_id varchar(36) NOT NULL,
    issuer_auth_version bigint NOT NULL CHECK(issuer_auth_version >= 0),
    used_at timestamptz,
    FOREIGN KEY (access_id,tenant_id,service_plugin_id) REFERENCES public.service_access(id,tenant_id,service_plugin_id) ON DELETE CASCADE
);
CREATE INDEX service_access_credential_grants_expiry_idx ON public.service_access_credential_grants(expires_at);
