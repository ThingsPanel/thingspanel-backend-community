-- HOLD/test-only MySQL/MariaDB candidate. No production registration.
-- Existing plugin_installations and all legacy rows are unchanged.
-- Requires engine/version with enforced CHECK constraints (validate actual target before deployment).
CREATE TABLE IF NOT EXISTS plugin_install_selection_heads (
 installation_id varchar(36) NOT NULL,
 revision bigint NOT NULL,
 active_id varchar(36) NOT NULL DEFAULT '',
 pending_id varchar(36) NOT NULL DEFAULT '',
 PRIMARY KEY (installation_id),
 CONSTRAINT ck_plugin_selection_head_revision CHECK (revision >= 0),
 CONSTRAINT ck_plugin_selection_head_distinct CHECK (active_id = '' OR pending_id = '' OR active_id <> pending_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
CREATE TABLE IF NOT EXISTS plugin_install_selections (
 id varchar(36) NOT NULL,
 installation_id varchar(36) NOT NULL,
 operation_id varchar(36) NOT NULL,
 prior_generation bigint NOT NULL,
 generation bigint NOT NULL,
 proof_json text NOT NULL,
 proof_sha256 varchar(64) NOT NULL,
 state varchar(16) NOT NULL,
 applied_receipt_sha256 varchar(64) NOT NULL DEFAULT '',
 created_at datetime(6) NOT NULL,
 updated_at datetime(6) NOT NULL,
 PRIMARY KEY (id),
 UNIQUE KEY uq_plugin_selection_op (installation_id, operation_id),
 UNIQUE KEY uq_plugin_selection_gen (installation_id, generation),
 CONSTRAINT ck_plugin_selection_prior_generation CHECK (prior_generation >= 0),
 CONSTRAINT ck_plugin_selection_generation CHECK (generation > prior_generation),
 CONSTRAINT ck_plugin_selection_state_receipt CHECK (
  (state IN ('pending','cancelled') AND applied_receipt_sha256 = '')
  OR (state IN ('active','retired') AND CHAR_LENGTH(applied_receipt_sha256) = 64)
 ),
 CONSTRAINT ck_plugin_selection_proof_length CHECK (CHAR_LENGTH(proof_sha256) = 64),
 CONSTRAINT ck_plugin_selection_updated CHECK (updated_at >= created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;
