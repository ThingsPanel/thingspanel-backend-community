package sql

import "embed"

//go:embed netatmo_review/001_private_weather.sql
var netatmoReviewMigrationFiles embed.FS

func NetatmoReviewMigrations() ([]NativeBindingMigration, error) {
	const name = "netatmo_review/001_private_weather.sql"
	b, e := netatmoReviewMigrationFiles.ReadFile(name)
	if e != nil {
		return nil, e
	}
	return []NativeBindingMigration{{FileName: name, Contents: b}}, nil
}
