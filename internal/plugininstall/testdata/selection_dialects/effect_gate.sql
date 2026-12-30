-- HOLD: explicit disposable SQLite and PostgreSQL test migration only.
CREATE TABLE IF NOT EXISTS plugin_install_effect_gates (
 installation_id varchar(36) PRIMARY KEY REFERENCES plugin_installations(id),
 mode varchar(16) NOT NULL CHECK (mode IN ('legacy','selected')),
 epoch bigint NOT NULL CHECK (epoch >= 0),
 operation_id varchar(36) NOT NULL,
 generation bigint NOT NULL CHECK (generation >= 0),
 state varchar(16) NOT NULL CHECK (state IN ('idle','reserved','inflight','uncertain')),
 claim varchar(36) NOT NULL,
 CHECK ((mode='legacy' AND state='idle' AND operation_id='' AND claim='')
 OR (state<>'idle' AND epoch>0 AND length(operation_id)=36 AND length(claim)=36))
);
