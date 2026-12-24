package devicemetadata

import (
	"context"
	"os"
	"testing"

	"encore.dev/beta/errs"
	"github.com/jackc/pgx/v5"
)

func TestRuntimeEventsPostgres(t *testing.T) {
	dsn := os.Getenv("TP_READINGS_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL readings fixture")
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
 CREATE TABLE public.event_datas(id text,tenant_id text,device_id text,identify text,ts timestamptz,data json);
 INSERT INTO public.devices VALUES ('d','a');
 INSERT INTO public.event_datas VALUES ('1','a','d','temp',now(),'false'),('2','b','d','temp',now(),'999'),('3','a','d','other',now(),NULL),('4','a','other','temp',now(),'42');`)
	if err != nil {
		t.Fatal(err)
	}
	items, n, err := readEventSnapshot(ctx, tx, "a", "d", "temp", 1, 10)
	if err != nil || n != 1 || len(items) != 1 || items[0].Datum == nil || *items[0].Datum != "false" {
		t.Fatalf("events %+v %d %v", items, n, err)
	}
	items, n, err = readEventSnapshot(ctx, tx, "a", "d", "", 2, 1)
	if err != nil || n != 2 || len(items) != 1 || items[0].ID != "1" {
		t.Fatalf("second page %+v %d %v", items, n, err)
	}
	_, _, err = readEventSnapshot(ctx, tx, "b", "d", "", 1, 10)
	if errs.Code(err) != errs.NotFound {
		t.Fatalf("foreign device: %v", err)
	}
}
func TestEventPageMissingDSN(t *testing.T) {
	t.Setenv(readingsDSN, "")
	if _, _, err := eventPage(context.Background(), "a", "d", "", 1, 10); errs.Code(err) != errs.Unavailable {
		t.Fatalf("missing DSN: %v", err)
	}
}
