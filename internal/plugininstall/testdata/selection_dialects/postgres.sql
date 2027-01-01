-- HOLD/test-only candidate; not registered in the production migration chain.
-- Existing plugin_installations and all legacy rows are unchanged.
CREATE TABLE IF NOT EXISTS plugin_install_selection_heads (
 installation_id varchar(36) PRIMARY KEY,
 revision bigint NOT NULL CHECK (revision >= 0),
 active_id varchar(36) NOT NULL DEFAULT '',
 pending_id varchar(36) NOT NULL DEFAULT '',
 CONSTRAINT ck_plugin_selection_head_distinct CHECK (active_id = '' OR pending_id = '' OR active_id <> pending_id)
);
CREATE TABLE IF NOT EXISTS plugin_install_selections (
 id varchar(36) PRIMARY KEY,
 installation_id varchar(36) NOT NULL,
 operation_id varchar(36) NOT NULL,
 prior_generation bigint NOT NULL CHECK (prior_generation >= 0),
 generation bigint NOT NULL,
 proof_json text NOT NULL,
 proof_sha256 varchar(64) NOT NULL,
 state varchar(16) NOT NULL,
 applied_receipt_sha256 varchar(64) NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL,
 updated_at timestamptz NOT NULL,
 CONSTRAINT uq_plugin_selection_op UNIQUE (installation_id, operation_id),
 CONSTRAINT uq_plugin_selection_gen UNIQUE (installation_id, generation),
 CONSTRAINT ck_plugin_selection_generation CHECK (generation > prior_generation),
 CONSTRAINT ck_plugin_selection_state_receipt CHECK (
  (state IN ('pending','cancelled') AND applied_receipt_sha256 = '')
  OR (state IN ('active','retired') AND char_length(applied_receipt_sha256) = 64)
 ),
 CONSTRAINT ck_plugin_selection_proof_length CHECK (char_length(proof_sha256) = 64),
 CONSTRAINT ck_plugin_selection_updated CHECK (updated_at >= created_at)
);
