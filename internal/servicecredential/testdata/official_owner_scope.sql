-- Exact users table from sql/1.sql, auth_version from sql/auth/001_identity.sql, install table from sql/34.sql.
CREATE TABLE public.users (
	id varchar(36) NOT NULL,
	"name" varchar(255) NULL,
	phone_number varchar(50) NOT NULL,
	email varchar(255) NOT NULL,
	status varchar(2) NULL, -- 用户状态 F-冻结 N-正常
	authority varchar(50) NULL, -- 权限类型 TENANT_ADMIN-租户管理员 TENANT_USER-租户用户 SYS_ADMIN-系统管理员
	"password" varchar(255) NOT NULL,
	tenant_id varchar(36) NULL,
	remark varchar(255) NULL,
	additional_info json NULL DEFAULT '{}'::json,
	created_at timestamptz(6) NULL,
	updated_at timestamptz(6) NULL,
	CONSTRAINT users_pkey PRIMARY KEY (id),
	CONSTRAINT users_un UNIQUE (email)
);
ALTER TABLE users ADD COLUMN IF NOT EXISTS auth_version bigint NOT NULL DEFAULT 0 CHECK (auth_version >= 0);
-- Plugin installation records (PLUGIN-UI). One row per (tenant, plugin); never stores secret values. Idempotent.
CREATE TABLE IF NOT EXISTS plugin_installations (
 id varchar(36) PRIMARY KEY,
 tenant_id varchar(36) NOT NULL,
 plugin_id varchar(64) NOT NULL,
 state varchar(24) NOT NULL,
 desired varchar(16) NOT NULL,
 generation bigint NOT NULL DEFAULT 0,
 catalog_version varchar(64) NOT NULL DEFAULT '',
 config_public text NOT NULL DEFAULT '{}',
 secret_keys text NOT NULL DEFAULT '[]',
 health varchar(16) NOT NULL DEFAULT '',
 op_id varchar(36) NOT NULL DEFAULT '',
 op_step varchar(32) NOT NULL DEFAULT '',
 op_attempts integer NOT NULL DEFAULT 0,
 error_code varchar(48) NOT NULL DEFAULT '',
 idempotency_key varchar(128) NOT NULL DEFAULT '',
 lease_owner varchar(64) NOT NULL DEFAULT '',
 lease_until timestamptz,
 maintained_at timestamptz,
 created_at timestamptz NOT NULL,
 updated_at timestamptz NOT NULL,
 CONSTRAINT uq_plugin_install_tenant_plugin UNIQUE (tenant_id, plugin_id)
);
CREATE TABLE IF NOT EXISTS plugin_install_events (
 id bigserial PRIMARY KEY,
 installation_id varchar(36) NOT NULL,
 op_id varchar(36) NOT NULL,
 step varchar(32) NOT NULL,
 outcome varchar(16) NOT NULL,
 code varchar(48) NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_plugin_install_events_inst ON plugin_install_events (installation_id, id);
