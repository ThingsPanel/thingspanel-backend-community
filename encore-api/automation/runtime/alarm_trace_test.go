package runtime

import (
	"context"
	"database/sql"
	"encore.app/automation/domain"
	"encore.app/automation/ports"
	"encore.app/automation/store"
	_ "github.com/jackc/pgx/v5/stdlib"
	"os"
	"testing"
	"time"
)

type traceResolver struct {
	ports.NotificationOwner
	policy ports.NotificationPolicy
}

func (n *traceResolver) ResolvePolicy(context.Context, string, string) (ports.NotificationPolicy, error) {
	return n.policy, nil
}
func TestAlarmTraceSnapshot(t *testing.T) {
	if os.Getenv("TRACE_LOCAL_PG") != "1" {
		t.Skip("requires local PostgreSQL Unix socket")
	}
	db, err := sql.Open("pgx", "host=/tmp dbname=postgres sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	_, err = db.Exec(`SET search_path=pg_temp;
CREATE TEMP TABLE alarm_transitions(id text,episode_id text,tenant_id text,kind text,seq bigint,revision int,epoch bigint,evidence jsonb,created_at timestamptz default now(),unique(episode_id,kind,seq));
CREATE TEMP TABLE auto_outbox(id text,tenant_id text,run_id text,step_id text,kind text,scope_key text,generation bigint,idempotency_key text unique,payload jsonb,state text,accepted_ref text)`)
	if err != nil {
		t.Fatal(err)
	}
	st := store.New(db)
	n := &traceResolver{}
	r := New(st, nil, n, nil, time.Now)
	rule := &store.Rule{TenantID: "a", ID: "rule", BindingSource: "template", Definition: domain.Definition{Alarm: &domain.AlarmSpec{NotifyUseDefault: true}}}
	ep := &store.Episode{ID: "ep", TenantID: "a", SubjectID: "device"}
	for i, kind := range []string{TransitionQualified, TransitionClear} {
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if _, err = st.AddTransition(ctx, tx, &store.Transition{ID: kind, TenantID: "a", EpisodeID: ep.ID, Kind: kind, Evidence: map[string]any{"original": true}}); err != nil {
			t.Fatal(err)
		}
		if err = r.enqueueAlarmNotification(ctx, tx, rule, ep, kind, kind); err != nil {
			t.Fatal(err)
		}
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
		n.policy = ports.NotificationPolicy{Configured: true, PolicyID: "original", GroupRevision: int64(i + 1)}
	}
	trs, err := st.ListTransitions(ctx, ep.ID)
	if err != nil || len(trs) != 2 {
		t.Fatal(err, len(trs))
	}
	if err = st.AttachAlarmTrace(ctx, "a", ep.ID, trs); err != nil {
		t.Fatal(err)
	}
	for _, tr := range trs {
		obj := tr.Evidence.(map[string]any)
		v := obj["notification"].(map[string]any)
		if obj["original"] != true || v["source"] != "template" {
			t.Fatal(obj)
		}
		if tr.Kind == TransitionQualified && (v["reason"] != "no_default" || v["eventId"] != nil) {
			t.Fatal(v)
		}
		if tr.Kind == TransitionClear && (v["revision"] != float64(1) || v["outboxState"] != "pending") {
			t.Fatal(v)
		}
	}
}

func TestFixedRuleBindingTrace(t *testing.T) {
	base := &store.Rule{ID: "fixed", DefinitionHash: "unchanged"}
	for _, source := range []string{"template", "device"} {
		got, err := bindRule(base, &bindingResolution{Binding: &store.Binding{ID: "b", Source: source}})
		if err != nil || got.BindingSource != source || got.BindingID != "b" || got.DefinitionHash != "unchanged" || got.BindingParams != nil || base.BindingSource != "" || base.BindingID != "" {
			t.Fatal(got, err)
		}
	}
	got, err := bindRule(base, nil)
	if err != nil || got != base {
		t.Fatal("unbound rule changed")
	}
}
