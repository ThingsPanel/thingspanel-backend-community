-- HOLD: explicit isolated staged migration; never register in production.
CREATE TABLE IF NOT EXISTS plugin_install_first_births (
 installation_id varchar(36) PRIMARY KEY REFERENCES plugin_installations(id),
 tenant_id varchar(36) NOT NULL,
 plugin_id varchar(64) NOT NULL,
 service_key varchar(128) NOT NULL UNIQUE,
 operation_id varchar(36) NOT NULL UNIQUE,
 allocation_reference varchar(128) NOT NULL UNIQUE,
 state varchar(16) NOT NULL CHECK (state IN ('reserved','tombstoned')),
 birth_json text NOT NULL,
 birth_sha256 varchar(64) NOT NULL CHECK (length(birth_sha256)=64),
 tombstoned_unix_milli bigint NOT NULL DEFAULT 0,
 UNIQUE (tenant_id, plugin_id),
 CHECK ((state='reserved' AND tombstoned_unix_milli=0) OR (state='tombstoned' AND tombstoned_unix_milli>0))
);
