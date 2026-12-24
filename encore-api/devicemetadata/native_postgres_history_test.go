package devicemetadata

import (
	"context"
	"encore.dev/beta/errs"
	"github.com/jackc/pgx/v5"
	"os"
	"testing"
)

func TestPostgresHistorySnapshot(t *testing.T) {
	dsn := os.Getenv("TP_READINGS_TEST_DSN")
	if dsn == "" {
		t.Skip("isolated PostgreSQL reading fixture required")
	}
	ctx := context.Background()
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `CREATE TABLE public.devices(id text,tenant_id text);
 CREATE TABLE public.telemetry_datas(device_id text,tenant_id text,key text,ts bigint,number_v float8,bool_v bool,string_v text);
 INSERT INTO public.devices VALUES('dev','63a4b529');
 INSERT INTO public.telemetry_datas VALUES
 ('dev','63a4b529','k',1000,0,NULL,NULL),
 ('dev','63a4b529','k',1001,NULL,false,NULL),
 ('dev','63a4b529','k',1002,NULL,NULL,'42'),
 ('dev','63a4b529','k',1003,30,NULL,NULL),
 ('dev','63a4b529','other',1002,21,NULL,NULL),
 ('dev','foreign','k',1001,50,NULL,NULL),
 ('dev',NULL,'k',1000,70,NULL,NULL);`)
	if err != nil {
		t.Fatal(err)
	}
	latest, err := readCurrentSnapshot(ctx, tx, "63a4b529", "dev", "latest-telemetry", true)
	if err != nil || len(latest) != 1 || latest[0].Ts.UnixMilli() != 1003 || string(latest[0].Value) != "30" {
		t.Fatalf("latest: %v %v", latest, err)
	}
	for n, want := range []string{`"42"`, "false", "0", ""} {
		rows, total, err := readHistorySnapshot(ctx, tx, "63a4b529", "dev", "k", 1000, 1002, n+1, 1)
		if err != nil || total != 3 {
			t.Fatal(err, total)
		}
		if n == 3 && len(rows) == 0 {
			continue
		}
		if len(rows) != 1 || string(rows[0].Value) != want || rows[0].Ts.UnixMilli() != int64(1002-n) {
			t.Fatal(n, rows)
		}
	}
	for _, id := range []string{"foreign", normalizePrincipalID("63a4b529")} {
		if _, _, err := readHistorySnapshot(ctx, tx, id, "dev", "k", 1000, 1002, 1, 3); errs.Code(err) != errs.NotFound {
			t.Fatal(err)
		}
	}
}
