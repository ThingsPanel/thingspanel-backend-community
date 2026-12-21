package notificationcutover

import (
	"bytes"
	"encoding/json"
	"testing"

	"encore.app/automation/domain"
)

func fixture() Manifest {
	return Manifest{Tenant: "t", Deployment: "d", Default: "alarm", Routes: []Route{{"alias", "alarm", 3, "alarm"}, {"second", "direct", 8, "direct"}}}
}

func TestRejectAmbiguousOrCrossTenantManifest(t *testing.T) {
	m := fixture()
	if m.Validate("d", "t") != nil || m.Validate("d", "other") == nil || m.Validate("other", "t") == nil {
		t.Fatal("scope check")
	}
	for _, change := range []func(*Manifest){
		func(m *Manifest) { m.Default = "unknown" }, func(m *Manifest) { m.Default = "direct" },
		func(m *Manifest) { m.Routes[1].Alias = "alias" }, func(m *Manifest) { m.Routes[1].Policy = "alarm" },
		func(m *Manifest) { m.Routes[1].Revision = 0 },
	} {
		m = fixture()
		change(&m)
		if m.Validate("d", "t") == nil {
			t.Fatal("accepted ambiguous manifest")
		}
	}
}

func TestRewriteOnlyNotificationReferences(t *testing.T) {
	raw := []byte(`{"alarm":{"notify_alias_id":"alias","level":"H"},"steps":[{"kind":"branch","then":[{"kind":"notify","notification_policy_id":"direct","notification_revision":8}],"else":[{"kind":"action","value":"unchanged"}]}],"untouched":9007199254740993}`)
	next, missing, err := fixture().Rewrite(raw, true)
	if err != nil || missing || bytes.Contains(next, []byte("revision")) || bytes.Contains(next, []byte("alias")) || !bytes.Contains(next, []byte("9007199254740993")) {
		t.Fatalf("unexpected result %s %v", next, err)
	}
	var d domain.Definition
	if json.Unmarshal(next, &d) != nil || d.Alarm.NotifyPolicyID != "alarm" || d.Steps[0].Then[0].NotificationPolicyID != "direct" || d.Steps[0].Else[0].Value != "unchanged" {
		t.Fatal("lost policy or branch")
	}
	if again, _, e := fixture().Rewrite(next, true); e != nil || again != nil {
		t.Fatal("replayed migration created another revision")
	}
	for _, invalid := range []string{
		`{"alarm":{"notify_alias_id":"gone"}}`,
		`{"alarm":{"notify_policy_id":"direct"}}`,
		`{"alarm":{"notify_policy_id":"alarm","notify_revision":2}}`,
		`{"alarm":{"notify_use_default":true,"notify_alias_id":"alias"}}`,
		`{"steps":[{"kind":"notify","notification_policy_id":"alarm"}]}`,
	} {
		if _, _, err := fixture().Rewrite([]byte(invalid), true); err == nil {
			t.Fatal("active ambiguous policy accepted")
		}
	}
}

func TestDisabledUnmatchedNeedsSelection(t *testing.T) {
	for _, raw := range []string{`{"alarm":{"notify_alias_id":"gone"}}`, `{"steps":[{"kind":"branch","else":[{"kind":"notify","notification_policy_id":"gone","notification_revision":9}]}]}`} {
		next, missing, err := fixture().Rewrite([]byte(raw), false)
		if next == nil {
			next = []byte(raw)
		}
		var d domain.Definition
		if err != nil || !missing || json.Unmarshal(next, &d) != nil || !d.NeedsNotificationSelection() {
			t.Fatal("unmatched rule could be re-enabled", err)
		}
	}
}
