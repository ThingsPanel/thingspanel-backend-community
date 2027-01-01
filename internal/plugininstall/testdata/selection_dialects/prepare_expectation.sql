-- HOLD: explicit isolated fixture only; not a production migration.
CREATE TABLE IF NOT EXISTS plugin_install_prepare_intent_expectations (
 selection_id varchar(36) PRIMARY KEY REFERENCES plugin_install_selections(id),
 installation_id varchar(36) NOT NULL REFERENCES plugin_installations(id),
 operation_id varchar(36) NOT NULL,
 expectation_json text NOT NULL,
 expectation_sha256 varchar(64) NOT NULL CHECK (length(expectation_sha256)=64),
 UNIQUE (installation_id, operation_id)
);
