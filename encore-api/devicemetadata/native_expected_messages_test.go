package devicemetadata

import (
	"context"
	"encore.dev/beta/errs"
	"github.com/jackc/pgx/v5"
	"net/url"
	"os"
	"testing"
)

func TestExpectedMessageScope(t *testing.T) {
	dsn := os.Getenv("TP_READINGS_TEST_DSN")
	if dsn == "" {
		t.Skip("requires an empty isolated PostgreSQL database")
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
	_, err = tx.Exec(ctx, `CREATE TABLE public.expected_datas(id text primary key,device_id text,tenant_id text,status text,payload jsonb,created_at timestamptz default now(),send_type text default 'command',send_time timestamptz,message text,expiry_time timestamptz,label text);
 CREATE TABLE public.broker_expected_context(expected_id text,tenant_id text,device_id text);
 INSERT INTO public.expected_datas(id,device_id,tenant_id,status,payload) VALUES('a','d','t','pending','false'),('b','d','t','sent','0'),('c','d','foreign','pending','1'),('e','x','t','pending','2');
 INSERT INTO public.broker_expected_context VALUES('a','t','d');`)
	if err != nil {
		t.Fatal(err)
	}
	page, err := listExpected(ctx, tx, "t", "d", url.Values{"pageSize": {"1"}, "page": {"2"}})
	if err != nil || page.Total != 2 || len(page.Items) != 1 {
		t.Fatal(err, page)
	}
	for id, code := range map[string]errs.ErrCode{"b": errs.Aborted, "c": errs.NotFound, "e": errs.NotFound} {
		if err := cancelExpected(ctx, tx, "t", "d", id); errs.Code(err) != code {
			t.Fatal(id, err)
		}
	}
	if err := cancelExpected(ctx, tx, "t", "d", "a"); err != nil {
		t.Fatal(err)
	}
	if err := cancelExpected(ctx, tx, "t", "d", "a"); errs.Code(err) != errs.NotFound {
		t.Fatal(err)
	}
	var n int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM public.broker_expected_context").Scan(&n); err != nil || n != 0 {
		t.Fatal(err, n)
	}
	page, err = listExpected(ctx, tx, "t", "d", url.Values{"status": {"pending"}})
	if err != nil || page.Total != 0 {
		t.Fatal(err, page)
	}
}
