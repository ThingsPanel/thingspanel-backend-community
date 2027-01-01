-- HOLD: isolated staged storage only; never register as production migration.
CREATE TABLE IF NOT EXISTS plugin_install_host_registration_evidence (
 registration_id varchar(36) PRIMARY KEY,
 registration_epoch varchar(36) NOT NULL UNIQUE,
 host_key varchar(256) NOT NULL UNIQUE,
 deployment_anchor varchar(128) NOT NULL UNIQUE,
 state_lineage varchar(128) NOT NULL UNIQUE,
 daemon_epoch varchar(128) NOT NULL UNIQUE,
 daemon_scope_proof varchar(128) NOT NULL UNIQUE,
 challenge_reference varchar(128) NOT NULL UNIQUE,
 challenge_receipt varchar(128) NOT NULL UNIQUE,
 registration_operation varchar(36) NOT NULL UNIQUE,
 state varchar(16) NOT NULL CHECK (state IN ('recorded','revoked')),
 revision bigint NOT NULL,
 registration_json text NOT NULL,
 registration_sha256 varchar(64) NOT NULL CHECK (length(registration_sha256)=64),
 revocation_json text NOT NULL DEFAULT '',
 revocation_sha256 varchar(64) NOT NULL DEFAULT '',
 CHECK ((state='recorded' AND revision=1 AND revocation_json='' AND revocation_sha256='')
 OR (state='revoked' AND revision=2 AND revocation_json<>'' AND length(revocation_sha256)=64))
);
