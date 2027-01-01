-- Candidate ONLY: in testdata so wildcard migration runners never apply it. Allocate next migration number and register only after maintainer review (PR #314 uses 002).
-- Existing service_access(id varchar36 PK, tenant_id varchar36, service_plugin_id varchar36).
ALTER TABLE public.service_access ADD CONSTRAINT service_access_credential_scope_unique UNIQUE (id, tenant_id, service_plugin_id);
CREATE TABLE public.service_access_credentials (
    access_id varchar(36) PRIMARY KEY,
    tenant_id varchar(36) NOT NULL,
    service_plugin_id varchar(36) NOT NULL,
    service_identifier varchar(100) NOT NULL,
    kind varchar(32) NOT NULL CHECK (kind IN ('hap_ip_v1','netatmo_oauth_v1')),
    revision bigint NOT NULL CHECK (revision > 0),
    key_version integer NOT NULL CHECK(key_version > 0),
    ciphertext bytea,
    state varchar(16) NOT NULL CHECK(state IN ('ready','refreshing','reauthorize','revoked')),
    operation_id varchar(64),
    claimed_at timestamptz,
    updated_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (access_id,tenant_id,service_plugin_id) REFERENCES public.service_access(id,tenant_id,service_plugin_id) ON DELETE CASCADE,
    CHECK ((state IN ('ready','refreshing')) = (ciphertext IS NOT NULL)),
    CHECK ((state = 'refreshing') = (operation_id IS NOT NULL AND claimed_at IS NOT NULL))
);
CREATE INDEX service_access_credentials_sweep_idx ON public.service_access_credentials (claimed_at) WHERE state='refreshing';
