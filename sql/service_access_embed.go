package sql

import "embed"

//go:embed service_access/001_create_receipts.sql service_access/002_voucher_text.sql
var serviceAccessMigrationFiles embed.FS

func ServiceAccessMigrations() ([]NativeBindingMigration, error) {
	var migrations []NativeBindingMigration
	for _, name := range []string{"service_access/001_create_receipts.sql", "service_access/002_voucher_text.sql"} {
		contents, err := serviceAccessMigrationFiles.ReadFile(name)
		if err != nil {
			return nil, err
		}
		migrations = append(migrations, NativeBindingMigration{FileName: name, Contents: contents})
	}
	return migrations, nil
}
