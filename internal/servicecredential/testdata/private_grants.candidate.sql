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

-- HAP review-only policy: one owner-approved target per tenant/access. An
-- independently authorized owner adapter must establish the exact child AID.
-- Never derive it from a plugin response, runtime JSON, or a pairing record.
CREATE TABLE public.service_access_hap_targets (
    access_id varchar(36) PRIMARY KEY,
    tenant_id varchar(36) NOT NULL,
    service_plugin_id varchar(36) NOT NULL,
    revision bigint NOT NULL CHECK (revision > 0),
    credential_revision bigint NOT NULL CHECK (credential_revision > 0),
    approved_ip varchar(15) NOT NULL,
    approved_port integer NOT NULL CHECK (approved_port BETWEEN 1024 AND 65535),
    approved_accessory_id varchar(17) NOT NULL,
    approved_aid integer NOT NULL CHECK (approved_aid BETWEEN 1 AND 65535),
    active boolean NOT NULL,
    FOREIGN KEY (access_id,tenant_id,service_plugin_id) REFERENCES public.service_access(id,tenant_id,service_plugin_id) ON DELETE CASCADE
);
-- Receipt is separate from legacy generic grants; only explicitly target-pinned
-- grants are admissible by the HAP record-release broker.
CREATE TABLE public.service_access_hap_grant_targets (
    grant_sha256 char(64) PRIMARY KEY REFERENCES public.service_access_credential_grants(grant_sha256) ON DELETE CASCADE,
    target_revision bigint NOT NULL CHECK (target_revision > 0)
);

-- Review-only first pairing attempt fence. A failed/ambiguous claim remains
-- terminal; no automated retry or unpair. Approval must be independent.
CREATE TABLE public.service_access_hap_enroll_attempts (
    access_id varchar(36) PRIMARY KEY,
    tenant_id varchar(36) NOT NULL,
    service_plugin_id varchar(36) NOT NULL,
    issuer_user_id varchar(36) NOT NULL,
    issuer_auth_version bigint NOT NULL CHECK (issuer_auth_version >= 0),
    approved_ip varchar(15) NOT NULL,
    approved_port integer NOT NULL CHECK (approved_port BETWEEN 1024 AND 65535),
    approved_accessory_id varchar(17) NOT NULL,
    approved_aid integer NOT NULL CHECK (approved_aid BETWEEN 1 AND 65535),
    expires_at timestamptz NOT NULL,
    state varchar(16) NOT NULL CHECK (state IN ('claimed','completed')),
    FOREIGN KEY (access_id,tenant_id,service_plugin_id) REFERENCES public.service_access(id,tenant_id,service_plugin_id) ON DELETE CASCADE
);
