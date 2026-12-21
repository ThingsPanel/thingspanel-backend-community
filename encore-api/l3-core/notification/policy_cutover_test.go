//go:build notification_standalone

package notification

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	automations "encore.app/automation/store"
	"encore.app/internal/notificationcutover"
	"encore.app/l3-core/notification/contract"
)

// Use two independently migrated schemas. Only the reviewed manifest crosses
// the boundary, including when the current draft is newer than the release.
func TestNotificationUpgradePostgres(t *testing.T) {
	c, db := newMigratedTestStore(t)
	ctx := context.Background()
	c.managedSourceDeployment = "site"
	resolver, _ := sourceResolverFixture()
	b := resolver.Groups.(resolverFixture).group.Bindings[0]
	b.InstanceID = createFixtureInstance(t, c, "tenant")
	draft := contract.GroupCreate{Name: "released", Enabled: true, Bindings: []contract.GroupBinding{b}}
	g, err := c.CreateGroup(ctx, "tenant", "upgrade-create-group", strings.Repeat("1", 64), draft)
	if err != nil {
		t.Fatal(err)
	}
	draft.Name = "newer draft"
	if _, err := c.UpdateGroup(ctx, "tenant", g.ID, "upgrade-edit-group", strings.Repeat("2", 64), contract.GroupUpdate{ExpectedVersion: 1, GroupCreate: draft}); err != nil {
		t.Fatal(err)
	}
	m := notificationcutover.Manifest{Deployment: "site", Tenant: "tenant", Default: g.ID, Routes: []notificationcutover.Route{{Alias: "alias", Policy: g.ID, Revision: 1}}}
	if err := c.SeedPolicies(ctx, &m, false); err == nil {
		t.Fatal("unverified publication imported")
	}
	if _, err = db.Exec(`INSERT INTO notification_source_group_mappings(source_deployment_id,tenant_id,legacy_group_id,notification_group_id) VALUES('site','tenant','alias',$1)`, g.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO notification_source_group_revisions(source_deployment_id,tenant_id,legacy_group_id,notification_group_id,group_revision) VALUES('site','tenant','alias',$1,1)`, g.ID); err != nil {
		t.Fatal(err)
	}
	if err = c.SeedPolicies(ctx, &m, false); err != nil {
		t.Fatal(err)
	}
	assertDefault := func(want int64) {
		t.Helper()
		got, err := c.PolicyAt(ctx, "tenant", "site", "", time.Now().Add(time.Minute))
		if err != nil || got.Revision != want || got.Published != (want > 0) {
			t.Fatalf("default %+v, want revision %d, err=%v", got, want, err)
		}
	}
	assertDefault(0)
	rulesDB := openNotificationTestDB(t)
	for _, file := range []string{"1_init.up.sql", "9_bundles.up.sql"} {
		sql, err := os.ReadFile("../../automation/migrations/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = rulesDB.Exec(string(sql)); err != nil {
			t.Fatal(err)
		}
	}
	rules := automations.New(rulesDB)
	if _, err = rulesDB.Exec(`INSERT INTO auto_rules (id,tenant_id,name,kind,enabled,revision,definition,definition_hash) VALUES
 ('live','tenant','enabled','alarm_policy',true,1,'{"alarm":{"notify_alias_id":"alias"},"custom":9007199254740993}','old'),
 ('inactive','tenant','disabled','alarm_policy',false,1,'{"alarm":{"notify_alias_id":"missing"}}','old'),
 ('other','other-tenant','foreign','alarm_policy',true,1,'{"alarm":{"notify_alias_id":"alias"}}','old');
 INSERT INTO auto_rule_revisions(rule_id,revision,definition,definition_hash) SELECT id,revision,definition,definition_hash FROM auto_rules;
 INSERT INTO auto_outbox(id,tenant_id,kind,scope_key,generation,idempotency_key,payload,state)
 VALUES('event','tenant','notification','scope',1,'key','{}','pending')`); err != nil {
		t.Fatal(err)
	}
	if _, err = rules.MigratePolicyChoices(ctx, m, false); err == nil {
		t.Fatal("pending delivery ignored")
	}
	if _, err = rulesDB.Exec("UPDATE auto_outbox SET state='handed_off' WHERE id='event'"); err != nil {
		t.Fatal(err)
	}
	var expectedHash string
	check := func(apply bool) {
		t.Helper()
		result, err := rules.MigratePolicyChoices(ctx, m, apply)
		if result.ResultHash == "" || (apply && result.ResultHash != expectedHash) {
			t.Fatal("rule plan changed between preflight and apply")
		}
		expectedHash = result.ResultHash
		if err != nil || result.Applied != apply || result.Checked != 2 || result.Revisions != 1 || len(result.Reselect) != 1 || result.Reselect[0] != "inactive" {
			t.Fatalf("migration %+v, err=%v", result, err)
		}
	}
	check(false)
	if _, err = rules.MigratePolicyChoices(ctx, m, true); err == nil {
		t.Fatal("rules applied before publication")
	}
	if err = c.SeedPolicies(ctx, &m, true); err != nil {
		t.Fatal(err)
	}
	assertDefault(1)
	if err = c.SeedPolicies(ctx, &m, true); err == nil {
		t.Fatal("repeated publication import")
	}
	check(true)
	result, err := rules.MigratePolicyChoices(ctx, m, true)
	if err != nil || result.Revisions != 0 || result.ResultHash != expectedHash {
		t.Fatal("non-idempotent migration", result, err)
	}
	var verified bool
	err = rulesDB.QueryRow(`SELECT
 (SELECT enabled AND revision=2 AND version=2 AND definition->'alarm'->>'notify_policy_id'=$1
  AND NOT (definition->'alarm' ? 'notify_alias_id') AND definition->>'custom'='9007199254740993' FROM auto_rules WHERE id='live')
 AND (SELECT NOT enabled AND version=1 FROM auto_rules WHERE id='inactive')
 AND (SELECT version=1 FROM auto_rules WHERE id='other')
 AND (SELECT count(*)=4 FROM auto_rule_revisions)
 AND (SELECT definition->'alarm'->>'notify_alias_id'='alias' FROM auto_rule_revisions WHERE rule_id='live' AND revision=1)`, g.ID).Scan(&verified)
	if err != nil || !verified {
		t.Fatalf("rule revision or isolation verification failed: %v", err)
	}
}
