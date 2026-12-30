-- Opt-in PostgreSQL prototype, independently versioned component; no historical schema rewrite.
ALTER TABLE public.service_access ADD CONSTRAINT service_access_credential_scope_unique UNIQUE (id, tenant_id, service_plugin_id);
CREATE TABLE public.service_access_credentials (
    access_id varchar(36) CONSTRAINT service_access_credentials_pkey PRIMARY KEY,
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
    CONSTRAINT service_access_credentials_scope_fk FOREIGN KEY (access_id,tenant_id,service_plugin_id) REFERENCES public.service_access(id,tenant_id,service_plugin_id) ON DELETE CASCADE,
    CONSTRAINT service_access_credentials_cipher_state CHECK ((state IN ('ready','refreshing')) = (ciphertext IS NOT NULL)),
    CONSTRAINT service_access_credentials_op_state CHECK ((state = 'refreshing') = (operation_id IS NOT NULL AND claimed_at IS NOT NULL))
);
CREATE INDEX service_access_credentials_sweep_idx ON public.service_access_credentials (claimed_at) WHERE state='refreshing';

CREATE TABLE public.service_access_netatmo_connect (
 access_id varchar(36) PRIMARY KEY,
 tenant_id varchar(36) NOT NULL,
 service_plugin_id varchar(36) NOT NULL,
 issuer_user_id varchar(36) NOT NULL,
 issuer_auth_version bigint NOT NULL CHECK(issuer_auth_version>=0),
 session_sha256 char(64) NOT NULL,
 state_sha256 char(64) NOT NULL UNIQUE,
 app_sha256 char(64) NOT NULL,
 target_station varchar(17) NOT NULL,
 instance_id varchar(64) NOT NULL,
 generation bigint NOT NULL CHECK(generation>0),
 credential_revision bigint NOT NULL CHECK(credential_revision>=0),
 phase varchar(16) NOT NULL CHECK(phase IN ('pending','exchanging','finished','authorized')),
 expires_at timestamptz NOT NULL,
 authorized_revision bigint CHECK(authorized_revision>0),
 CONSTRAINT netatmo_connect_consent_revision CHECK((phase='authorized')=(authorized_revision IS NOT NULL)),
 CONSTRAINT netatmo_connect_scope_fk FOREIGN KEY (access_id,tenant_id,service_plugin_id) REFERENCES public.service_access(id,tenant_id,service_plugin_id) ON DELETE CASCADE
);

CREATE TABLE public.service_access_netatmo_binding (
 access_id varchar(36) PRIMARY KEY,
 tenant_id varchar(36) NOT NULL,
 device_id varchar(36) NOT NULL UNIQUE,
 external_number varchar(40) NOT NULL,
 CONSTRAINT netatmo_binding_device_fk FOREIGN KEY(device_id) REFERENCES public.devices(id) ON DELETE CASCADE,
 CONSTRAINT netatmo_binding_consent_fk FOREIGN KEY(access_id) REFERENCES public.service_access_netatmo_connect(access_id) ON DELETE CASCADE
);
