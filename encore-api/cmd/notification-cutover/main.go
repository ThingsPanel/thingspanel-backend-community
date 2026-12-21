//go:build notification_standalone

// Command notification-cutover works on one reviewed tenant and one store at a time.
package main

import (
	"context"
	"encoding/json"
	"encore.app/automation/store"
	"encore.app/internal/notificationcutover"
	"encore.app/l3-core/notification"
	"encore.app/l3-core/notification/contract"
	"errors"
	"flag"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"io"
	"os"
	"time"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "cutover stopped:", err)
		os.Exit(1)
	}
}
func run() error {
	stage := flag.String("stage", "", "core or rules")
	tenant := flag.String("tenant", "", "expected tenant")
	expected := flag.String("database", "", "expected PostgreSQL database")
	apply := flag.Bool("apply", false, "commit this stage after verification")
	flag.Parse()
	if (*stage != "core" && *stage != "rules") || *expected == "" || *tenant == "" || flag.NArg() != 0 {
		return errors.New("specify stage, tenant and database")
	}
	var m notificationcutover.Manifest
	data, err := io.ReadAll(io.LimitReader(os.Stdin, (1<<20)+1))
	if err != nil || len(data) > 1<<20 || contract.DecodeStrictJSON(data, &m) != nil {
		return errors.New("invalid publication manifest")
	}
	if err = m.Validate(os.Getenv("NOTIFICATION_SOURCE_DEPLOYMENT_ID"), *tenant); err != nil {
		return err
	}
	cfg, err := pgx.ParseConfig("")
	if err != nil || cfg.Database != *expected || os.Getenv("PGDATABASE") != *expected {
		return errors.New("target database mismatch")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	var actual string
	if err = db.QueryRowContext(ctx, "SELECT current_database()").Scan(&actual); err != nil || actual != *expected {
		return errors.New("cannot verify database identity")
	}
	out := json.NewEncoder(os.Stdout)
	if *stage == "core" {
		if m.Applied {
			return errors.New("expected original source manifest")
		}
		keys, err := notification.NewAESGCMProtectorFromEnv()
		if err != nil {
			return errors.New("notification keyring unavailable")
		}
		s, err := notification.NewStore(notification.StoreOptions{DB: db, Protector: keys})
		if err != nil {
			return err
		}
		if err = s.SeedPolicies(ctx, &m, *apply); err != nil {
			return err
		}
		return out.Encode(m)
	}
	result, err := store.New(db).MigratePolicyChoices(ctx, m, *apply)
	if err != nil {
		return err
	}
	return out.Encode(result)
}
