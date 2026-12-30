package initialize

import (
	"fmt"
	"gorm.io/gorm"
	componentsql "project/sql"
)

const netatmoReviewMigrationModule = "netatmo-review-private"

// The explicit review flag is checked in initializePlatformSchema. Use an
// independent ledger owner and existing transaction exclusion; no change to
// service-access migrations or other components' migration checksums.
func ApplyNetatmoReviewSchema(db *gorm.DB) error {
	files, e := componentsql.NetatmoReviewMigrations()
	if e != nil {
		return e
	}
	return applyComponentMigrations(db, componentMigration{module: netatmoReviewMigrationModule, description: "Netatmo review private weather", lockKey: 0x4e455441544d4f52, files: files, verify: verifyNetatmoReviewSchema})
}
func verifyNetatmoReviewSchema(tx *gorm.DB) error {
	// Verify every field the credential, consent and import operations use.
	varchar := func(n int, nullable string) expectedNativeColumn {
		return expectedNativeColumn{dataType: "character varying", length: n, nullable: nullable}
	}
	scalar := func(kind, nullable string) expectedNativeColumn {
		return expectedNativeColumn{dataType: kind, nullable: nullable}
	}
	fixed := func(n int) expectedNativeColumn {
		return expectedNativeColumn{dataType: "character", length: n, nullable: "NO"}
	}
	n := "NO"
	y := "YES"
	for table, columns := range map[string]map[string]expectedNativeColumn{
		"service_access_credentials": {
			"access_id": varchar(36, n), "tenant_id": varchar(36, n), "service_plugin_id": varchar(36, n), "service_identifier": varchar(100, n), "kind": varchar(32, n), "revision": scalar("bigint", n), "key_version": scalar("integer", n), "ciphertext": scalar("bytea", y), "state": varchar(16, n), "operation_id": varchar(64, y), "claimed_at": scalar("timestamp with time zone", y), "updated_at": scalar("timestamp with time zone", n),
		},
		"service_access_netatmo_connect": {
			"access_id": varchar(36, n), "tenant_id": varchar(36, n), "service_plugin_id": varchar(36, n), "issuer_user_id": varchar(36, n), "issuer_auth_version": scalar("bigint", n), "session_sha256": fixed(64), "state_sha256": fixed(64), "app_sha256": fixed(64), "target_station": varchar(17, n), "instance_id": varchar(64, n), "generation": scalar("bigint", n), "credential_revision": scalar("bigint", n), "phase": varchar(16, n), "expires_at": scalar("timestamp with time zone", n), "authorized_revision": scalar("bigint", y),
		},
		"service_access_netatmo_binding": {"access_id": varchar(36, n), "tenant_id": varchar(36, n), "device_id": varchar(36, n), "external_number": varchar(40, n)},
	} {
		for field, expected := range columns {
			if e := verifyNativeColumn(tx, table, field, expected); e != nil {
				return e
			}
		}
	}
	// Critical PK/unique/FK enforcement must remain exact, validated and cascading.
	for _, c := range []struct{ table, name, def, kind string }{
		{"service_access", "service_access_credential_scope_unique", "UNIQUE (id, tenant_id, service_plugin_id)", "u"},
		{"service_access_credentials", "service_access_credentials_pkey", "PRIMARY KEY (access_id)", "p"},
		{"service_access_credentials", "service_access_credentials_scope_fk", "FOREIGN KEY (access_id, tenant_id, service_plugin_id) REFERENCES service_access(id, tenant_id, service_plugin_id) ON DELETE CASCADE", "f"},
		{"service_access_netatmo_connect", "service_access_netatmo_connect_pkey", "PRIMARY KEY (access_id)", "p"},
		{"service_access_netatmo_connect", "service_access_netatmo_connect_state_sha256_key", "UNIQUE (state_sha256)", "u"},
		{"service_access_netatmo_connect", "netatmo_connect_scope_fk", "FOREIGN KEY (access_id, tenant_id, service_plugin_id) REFERENCES service_access(id, tenant_id, service_plugin_id) ON DELETE CASCADE", "f"},
		{"service_access_netatmo_binding", "service_access_netatmo_binding_pkey", "PRIMARY KEY (access_id)", "p"},
		{"service_access_netatmo_binding", "service_access_netatmo_binding_device_id_key", "UNIQUE (device_id)", "u"},
		{"service_access_netatmo_binding", "netatmo_binding_device_fk", "FOREIGN KEY (device_id) REFERENCES devices(id) ON DELETE CASCADE", "f"},
		{"service_access_netatmo_binding", "netatmo_binding_consent_fk", "FOREIGN KEY (access_id) REFERENCES service_access_netatmo_connect(access_id) ON DELETE CASCADE", "f"},
	} {
		if e := verifyNativeConstraint(tx, c.table, c.name, c.def, c.kind); e != nil {
			return e
		}
	}
	// Native row checks are verified as validated and present. Application also
	// enforces exact phase/revision/state before touching ciphertext or polling.
	for table, names := range map[string][]string{
		"service_access_credentials":     {"service_access_credentials_kind_check", "service_access_credentials_revision_check", "service_access_credentials_key_version_check", "service_access_credentials_state_check", "service_access_credentials_cipher_state", "service_access_credentials_op_state"},
		"service_access_netatmo_connect": {"service_access_netatmo_connect_issuer_auth_version_check", "service_access_netatmo_connect_generation_check", "service_access_netatmo_connect_credential_revision_check", "service_access_netatmo_connect_phase_check", "service_access_netatmo_connect_authorized_revision_check", "netatmo_connect_consent_revision"},
	} {
		for _, name := range names {
			var ok bool
			e := tx.Raw("SELECT EXISTS(SELECT 1 FROM pg_constraint c JOIN pg_class t ON t.oid=c.conrelid JOIN pg_namespace n ON n.oid=t.relnamespace WHERE n.nspname='public' AND t.relname=? AND c.conname=? AND c.contype='c' AND c.convalidated)", table, name).Scan(&ok).Error
			if e != nil || !ok {
				return fmt.Errorf("missing Netatmo review constraint %s", name)
			}
		}
	}
	return nil
}
