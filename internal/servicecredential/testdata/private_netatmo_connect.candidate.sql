-- REVIEW ONLY. Single active browser connect flow per access. No raw state, code, tokens, or client secret persisted.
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
 CHECK((phase='authorized')=(authorized_revision IS NOT NULL)),
 FOREIGN KEY (access_id,tenant_id,service_plugin_id) REFERENCES public.service_access(id,tenant_id,service_plugin_id) ON DELETE CASCADE
);
