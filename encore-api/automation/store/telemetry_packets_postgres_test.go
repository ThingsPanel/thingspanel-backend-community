package store_test

import (
	"context"
	"encore.app/automation/domain"
	"encore.app/automation/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/stdlib"
	"os"
	"strings"
	"testing"
	"time"
)

func TestTelemetryPacketCrossPath(t *testing.T) {
	dsn := os.Getenv("AUTOMATION_RECEIPT_TEST_DSN")
	if dsn == "" {
		t.Skip("isolated automation fixture not configured")
	}
	cfg, err := automationReceiptFixtureConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin := stdlib.OpenDB(*cfg)
	defer admin.Close()
	schema := "packet_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err = admin.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec("DROP SCHEMA " + schema + " CASCADE")
	cfg.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	for _, file := range []string{"1_init", "2_ingress_causal", "17_telemetry_packets"} {
		raw, e := os.ReadFile("../migrations/" + file + ".up.sql")
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(string(raw)); e != nil {
			t.Fatal(e)
		}
	}
	ctx := context.Background()
	s := store.New(db)
	if _, err = db.Exec(`insert into auto_rules(id,tenant_id,name,kind,enabled,definition,definition_hash) values('x','tenant','test','automation',true,'{"kind":"automation"}','h')`); err != nil {
		t.Fatal(err)
	}
	for _, tenant := range []string{"tenant", "tenant", "other", "tenant"} {
		defs, e := s.ActiveDefinitions(ctx, tenant)
		if e != nil || (len(defs) == 1) != (tenant == "tenant") {
			t.Fatal(tenant, e, len(defs))
		}
	}
	if _, err = db.Exec("UPDATE auto_rules SET enabled=false"); err != nil {
		t.Fatal(err)
	}
	if defs, e := s.ActiveDefinitions(ctx, "tenant"); e != nil || len(defs) != 0 {
		t.Fatal("stale subscription", e)
	}

	a := store.IngestEvent{EventID: "a", TenantID: "tenant", DeviceID: "d", Signal: domain.SignalTelemetry, Quality: domain.QualityGood, Key: "x", Value: 1, InputClass: "telemetry", ObservedAt: time.Now().UTC(), Source: "owner"}
	b := a
	b.EventID = "b"
	b.Key = "y"
	b.Value = 2
	for i := 0; i < 2; i++ {
		if e := s.ProjectPackets(ctx, [][]store.IngestEvent{{a, b}}); e != nil {
			t.Fatal(e)
		}
	}
	rec, e := s.InsertEvent(ctx, &b)
	if e != nil || !rec.Duplicate || rec.Seq <= 0 {
		t.Fatalf("packet replay via raw: %+v %v", rec, e)
	}
	c := b
	c.EventID = "c"
	c.Value = 3
	rec, e = s.InsertEvent(ctx, &c)
	if e != nil || rec.Duplicate {
		t.Fatalf("raw receipt: %+v %v", rec, e)
	}
	if e = s.ProjectPackets(ctx, [][]store.IngestEvent{{c, b}}); e != nil {
		t.Fatal(e)
	}
	var packets, n, latest, unprocessed int
	if err = db.QueryRow("SELECT (SELECT count(*) FROM auto_telemetry_packets),count(*),(SELECT value::int FROM auto_state WHERE key='y'),count(*) FILTER(WHERE processed_at IS NULL) FROM auto_inbox_points").Scan(&packets, &n, &latest, &unprocessed); err != nil || packets != 1 || n != 3 || latest != 2 || unprocessed != 1 {
		t.Fatalf("packets %d points %d latest %d pending %d: %v", packets, n, latest, unprocessed, err)
	}

	// Duplicates spanning packet boundaries must not replace the first payload.
	d := a
	d.EventID = "d"
	d.Value = 4
	d.ObservedAt = a.ObservedAt.Add(time.Second)
	dup := d
	dup.Value = 90
	older := d
	older.EventID = "e"
	older.ObservedAt = a.ObservedAt.Add(-time.Second)
	older.Value = 5
	if err = s.ProjectPackets(ctx, [][]store.IngestEvent{{a, b}, {d, dup}, {older}, {dup}}); err != nil {
		t.Fatal(err)
	}
	var first int
	err = db.QueryRow(`SELECT count(*),max(value::int) FILTER(WHERE event_id='d'),
 (SELECT value::int FROM auto_state WHERE key='x'),
 (SELECT count(*) FROM auto_telemetry_packets) FROM auto_inbox_points`).Scan(&n, &first, &latest, &packets)
	if err != nil || n != 5 || first != 4 || latest != 4 || packets != 3 {
		t.Fatalf("mixed duplicate: points %d first %d latest %d packets %d err %v", n, first, latest, packets, err)
	}

	miss := d
	miss.EventID = "miss"
	miss.ObservedAt = d.ObservedAt.Add(time.Second)
	miss.Value = 8
	late := older
	late.EventID = "late"
	for i := 0; i < 2; i++ {
		if ok, err := s.ProjectAlarmMisses(ctx, []store.IngestEvent{miss}); err != nil || !ok {
			t.Fatalf("project miss: %v %v", ok, err)
		}
	}
	if ok, err := s.ProjectAlarmMisses(ctx, []store.IngestEvent{late}); err != nil || ok {
		t.Fatalf("late must fall back: %v %v", ok, err)
	}
	if err = db.QueryRow("SELECT count(*), (SELECT value::int FROM auto_state WHERE key='x') FROM auto_inbox WHERE event_id IN ('miss','late')").Scan(&n, &latest); err != nil || n != 1 || latest != 8 {
		t.Fatalf("atomic fallback: %v %d %d", err, n, latest)
	}
}
