package automation

import (
	"context"
	"strings"
	"testing"

	"encore.dev/beta/auth"
	"encore.dev/beta/errs"
	"encore.dev/et"

	"encore.app/automation/blueprint"
	"encore.app/automation/domain"
	"encore.app/automation/ports"
	"encore.app/automation/runtime"
	"encore.app/automation/store"
	"encore.app/l1-access/authn"
)

// serviceTestTenant is the explicitly authenticated fixture tenant.
// Every service-level test in this package shares it, so assertions are
// written as deltas or filtered by device rather than as global counts.
const serviceTestTenant = "test-tenant"

// svc wires the service to this test's runtime. Tests in this package reach the
// service methods directly instead of going through HTTP, because the point here
// is the contract between the template and the rule it creates — not the router.
func (e *testEnv) svc() *Service {
	const user = "test-service-admin"
	et.OverrideAuthInfo(auth.UID(user), &authn.Data{UserID: user, TenantID: serviceTestTenant, Roles: []string{"TENANT_ADMIN"}})
	e.t.Cleanup(func() { et.OverrideAuthInfo("", nil) })
	return &Service{rt: e.rt}
}

// The service used to return a fabricated tenant outside an authenticated
// request. Set a real Encore test principal only at the call sites that require
// service-level authorization; runtime-only tests remain unauthenticated.
func newAuthenticatedServiceEnv(t *testing.T) *testEnv {
	t.Helper()
	data := &authn.Data{UserID: runtime.NewID(), TenantID: serviceTestTenant, Roles: []string{"TENANT_ADMIN"}}
	et.OverrideAuthInfo(auth.UID(data.UserID), data)
	t.Cleanup(func() { et.OverrideAuthInfo("", nil) })
	if tenant, err := mustTenant(); err != nil || tenant != serviceTestTenant {
		t.Fatalf("authenticated service fixture not established: %v", err)
	}
	return newEnv(t)
}

func TestServiceRejectsMissingTenantIdentity(t *testing.T) {
	et.OverrideAuthInfo("", nil)
	defer et.OverrideAuthInfo("", nil)
	service := &Service{}
	if _, err := service.ListBlueprints(context.Background()); errs.Code(err) != errs.Unauthenticated {
		t.Fatalf("anonymous blueprint listing should stay unauthenticated, got %v", err)
	}
	if _, err := mustTenant(); errs.Code(err) != errs.Unauthenticated {
		t.Fatalf("missing identity must not fall back to a test tenant, got %v", err)
	}
}

// templateDevice registers a device the template can be pointed at.
//
// TenantID is left empty on purpose: fakeDirectory treats an empty tenant as
// visible to everyone, and the service-level endpoints use the explicit fixture tenant.
func (e *testEnv) templateDevice(id string, capabilities ...string) string {
	e.dir.devices[id] = ports.Device{ID: id, Name: "模板设备", Capabilities: capabilities}
	return id
}

func (e *testEnv) ruleCount() int {
	e.t.Helper()
	var n int
	if err := e.st.DB.QueryRowContext(e.ctx(),
		`SELECT count(*) FROM auto_rules WHERE tenant_id=$1 AND deleted_at IS NULL`,
		serviceTestTenant).Scan(&n); err != nil {
		e.t.Fatalf("count rules: %v", err)
	}
	return n
}

func (e *testEnv) activeEpisodes(policyKey string) int {
	e.t.Helper()
	var n int
	if err := e.st.DB.QueryRowContext(e.ctx(),
		`SELECT count(*) FROM alarm_episodes WHERE policy_key=$1 AND state='active'`,
		policyKey).Scan(&n); err != nil {
		e.t.Fatalf("count episodes: %v", err)
	}
	return n
}

func TestAutomationTemplatesAreListedWithTheirParameters(t *testing.T) {
	e := newAuthenticatedServiceEnv(t)
	resp, err := e.svc().ListBlueprints(e.ctx())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	seen := map[string]bool{}
	for _, bp := range resp.Blueprints {
		seen[bp.Key] = true
		if bp.Name == "" || bp.Guidance == "" {
			t.Errorf("%s: a template must explain itself without internal vocabulary", bp.Key)
		}
		if len(bp.Params) == 0 {
			t.Errorf("%s: a template with no parameters is not a template", bp.Key)
		}
		for _, p := range bp.Params {
			if p.Type == blueprint.ParamDevice && p.Default != "" {
				t.Errorf("%s.%s: a template must not pre-fill a device", bp.Key, p.Key)
			}
			if p.Type == blueprint.ParamPolicy && p.Default != "" {
				t.Errorf("%s.%s: a template must not pre-fill a notification group", bp.Key, p.Key)
			}
		}
	}
	if !seen["motion_then_light_off"] {
		t.Fatal("automation template missing")
	}
	for _, key := range []string{"sustained_high_temperature", "door_left_open", "device_offline"} {
		if seen[key] {
			t.Errorf("retired alarm template still listed: %s", key)
		}
		_, err := e.svc().InstantiateBlueprint(e.ctx(), key, &InstantiateBlueprintRequest{Version: 1})
		if errs.Code(err) != errs.NotFound {
			t.Errorf("retired template can still be requested: %s %v", key, err)
		}
	}
}

func TestATemplateCreatesAnOrdinaryRulePlusAnOrigin(t *testing.T) {
	e := newAuthenticatedServiceEnv(t)
	dev := e.templateDevice("bp-dev-1")

	rule, err := e.svc().InstantiateBlueprint(e.ctx(), "motion_then_light_off",
		&InstantiateBlueprintRequest{Version: 1, Values: map[string]string{"device": dev}})
	if err != nil {
		t.Fatalf("instantiate: %v", err)
	}
	// The rule is not a special kind of object: it is a normal rule with a
	// definition, a revision and a hash, which is what lets everything else
	// (validation, simulation, explain, runs) work unchanged.
	if rule.Kind != string(domain.KindAutomation) {
		t.Fatalf("want an automation, got %s", rule.Kind)
	}
	if rule.Revision != 1 || rule.DefinitionHash == "" {
		t.Fatalf("want a published revision 1 with a hash, got rev=%d hash=%q", rule.Revision, rule.DefinitionHash)
	}
	if len(rule.Definition.Steps) == 0 || rule.Definition.Alarm != nil {
		t.Fatal("expected an action flow")
	}

	got, err := e.svc().GetRuleBlueprint(e.ctx(), rule.ID)
	if err != nil {
		t.Fatalf("origin: %v", err)
	}
	if got.Origin == nil {
		t.Fatalf("a template instance must remember where it came from: %s", got.Note)
	}
	if got.Origin.BlueprintKey != "motion_then_light_off" || got.Origin.BlueprintVersion != 1 {
		t.Fatalf("wrong origin %+v", got.Origin)
	}
	if got.Origin.BlueprintRevision == "" {
		t.Fatalf("the origin must pin a revision, otherwise 'which template' is unanswerable")
	}
	// 5m is v1's default and the customer did not touch it, so it is not an
	// override. Recording it as one would block a later upgrade for no reason.
	if _, ok := got.Origin.Overrides["hold"]; ok {
		t.Fatalf("an untouched default must not be recorded as the customer's choice")
	}
}

func TestHistoricalAlarmTemplateKeepsItsOriginWithoutOfferingAnUpgrade(t *testing.T) {
	e := newAuthenticatedServiceEnv(t)
	def := e.alarmDefinition()
	def.Normalize()
	rule := &store.Rule{
		ID: runtime.NewID(), TenantID: serviceTestTenant, Name: "存量告警", Kind: def.Kind,
		Enabled: true, Definition: def, DefinitionHash: domain.DefinitionHash(def),
	}
	origin := &store.BlueprintInstance{
		RuleID: rule.ID, TenantID: rule.TenantID, BlueprintKey: "sustained_high_temperature",
		BlueprintVersion: 1, BlueprintRevision: "historical-v1", Params: map[string]string{"device": e.dev1},
		Overrides: map[string]string{}, Capabilities: []string{},
	}
	if err := e.st.CreateRuleWithOrigin(e.ctx(), rule, origin); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc().GetRuleBlueprint(e.ctx(), rule.ID)
	if err != nil || got.Origin == nil || got.Origin.BlueprintKey != origin.BlueprintKey || got.Origin.UpdateAvailable {
		t.Fatalf("historical origin changed: %+v %v", got, err)
	}
	up, err := e.svc().UpgradeRuleBlueprint(e.ctx(), rule.ID, &UpgradeBlueprintRequest{Version: 2})
	if err != nil || !up.Blocked {
		t.Fatalf("retired blueprint upgrade should be blocked: %+v %v", up, err)
	}
}

func TestAHandWrittenRuleHasNoOriginAndCannotBeUpgraded(t *testing.T) {
	e := newAuthenticatedServiceEnv(t)
	def := domain.Definition{
		Kind:  domain.KindAutomation,
		Mode:  domain.ModeSingle,
		Scope: domain.ScopeDevice,
		Trigger: domain.Trigger{Groups: []domain.Group{{Conditions: []domain.Condition{{
			Source: "self", Signal: domain.SignalTelemetry, Key: "x",
			Operator: domain.OpEq, Value: "1",
		}}}}},
		Targets: domain.TargetSpec{DeviceIDs: []string{e.dev1}},
		Steps: []domain.Step{{Kind: domain.StepAction, DeviceRef: "target",
			Action: "attribute", Identifier: "x", Value: "1"}},
	}
	// The service-level endpoints run under the fixed tenant authn returns
	// outside a real request, so the hand-written rule has to live there too.
	def.Normalize()
	if err := domain.Validate(&def); err != nil {
		t.Fatalf("test rule is invalid: %v", err)
	}
	rule := &store.Rule{
		ID: runtime.NewID(), TenantID: serviceTestTenant, Name: "手写规则", Kind: def.Kind,
		Enabled: true, Definition: def, DefinitionHash: domain.DefinitionHash(def),
	}
	if err := e.st.CreateRule(e.ctx(), rule); err != nil {
		t.Fatalf("create rule: %v", err)
	}

	got, err := e.svc().GetRuleBlueprint(e.ctx(), rule.ID)
	if err != nil {
		t.Fatalf("origin: %v", err)
	}
	if got.Origin != nil {
		t.Fatalf("a hand-written rule has no template origin")
	}
	if got.Note == "" {
		t.Fatalf("the absence must be explained, not left blank")
	}
	// Upgrading it is refused with a precondition failure rather than a 500.
	_, err = e.svc().UpgradeRuleBlueprint(e.ctx(), rule.ID, &UpgradeBlueprintRequest{Version: 2})
	if err == nil {
		t.Fatalf("want a refusal")
	}
	if ec := errs.Code(err); ec != errs.FailedPrecondition {
		t.Fatalf("want failed_precondition, got %v", ec)
	}
}

func TestAnUnknownDeviceIsRefusedAtInstantiation(t *testing.T) {
	e := newAuthenticatedServiceEnv(t)
	before := e.ruleCount()
	_, err := e.svc().InstantiateBlueprint(e.ctx(), "motion_then_light_off",
		&InstantiateBlueprintRequest{Values: map[string]string{"device": "no-such-device"}})
	if err == nil {
		t.Fatalf("want a refusal for a device that is not in the tenant")
	}
	if !strings.Contains(err.Error(), "no-such-device") {
		t.Fatalf("the refusal should name the device, got %v", err)
	}
	if n := e.ruleCount(); n != before {
		t.Fatalf("a refused instantiation left %d rules behind", n-before)
	}
}

func TestAMissingCapabilityIsRefusedOnlyWhenTheDirectoryKnows(t *testing.T) {
	e := newAuthenticatedServiceEnv(t)

	// The directory knows this device's capabilities and they do not include a
	// motion sensor. Creating the rule anyway would produce something that can
	// never fire.
	dev := e.templateDevice("bp-dev-7", "telemetry:power")
	_, err := e.svc().InstantiateBlueprint(e.ctx(), "motion_then_light_off",
		&InstantiateBlueprintRequest{Values: map[string]string{"device": dev}})
	if err == nil {
		t.Fatalf("want a refusal when the device demonstrably lacks the metric")
	}
	if !strings.Contains(err.Error(), "motion") {
		t.Fatalf("the refusal should name the missing field, got %v", err)
	}

	// A device whose capability list is simply absent is a different case: the
	// community device list does not expose one, so "empty" is not "missing".
	// Refusing here would make every template unusable on every real device.
	unknown := e.templateDevice("bp-dev-8")
	rule, err := e.svc().InstantiateBlueprint(e.ctx(), "motion_then_light_off",
		&InstantiateBlueprintRequest{Values: map[string]string{"device": unknown}})
	if err != nil {
		t.Fatalf("an unverifiable capability must not block creation: %v", err)
	}
	if rule.ID == "" {
		t.Fatalf("no rule created")
	}

	// ...but the preview must say so, instead of implying it was checked.
	prev, err := e.svc().PreviewBlueprint(e.ctx(), &BlueprintPreviewRequest{
		Key: "motion_then_light_off", Values: map[string]string{"device": unknown},
	})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if !prev.Valid {
		t.Fatalf("want valid=true with a warning, got %+v", prev.Issues)
	}
	if !hasBlueprintCode(prev.Issues, "capability_unverified") {
		t.Fatalf("want the unverified warning, got %+v", prev.Issues)
	}
}

func TestPreviewCreatesNothing(t *testing.T) {
	e := newAuthenticatedServiceEnv(t)
	dev := e.templateDevice("bp-dev-9")
	before := e.ruleCount()

	prev, err := e.svc().PreviewBlueprint(e.ctx(), &BlueprintPreviewRequest{
		Key: "motion_then_light_off", Values: map[string]string{"device": dev, "hold": "30s"},
	})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if !prev.Valid || prev.Definition == nil {
		t.Fatalf("want a definition back, got %+v", prev)
	}
	if prev.Definition.Mode != domain.ModeRestart {
		t.Fatalf("the motion template must re-arm the timer, got mode %s", prev.Definition.Mode)
	}
	if after := e.ruleCount(); after != before {
		t.Fatalf("preview created %d rules", after-before)
	}
}

func TestPreviewReportsEveryFieldProblemAtOnce(t *testing.T) {
	e := newAuthenticatedServiceEnv(t)
	prev, err := e.svc().PreviewBlueprint(e.ctx(), &BlueprintPreviewRequest{
		Key:    "motion_then_light_off",
		Values: map[string]string{"bad_key": "abc", "hold": "soon"},
	})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if prev.Valid {
		t.Fatalf("want valid=false")
	}
	// A form that only reports the first problem makes the customer resubmit
	// once per field.
	for _, code := range []string{"missing_param", "unknown_param", "invalid_duration"} {
		if !hasBlueprintCode(prev.Issues, code) {
			t.Fatalf("want %s among the issues, got %+v", code, prev.Issues)
		}
	}
}

func hasBlueprintCode(issues []blueprint.Issue, code string) bool {
	for _, i := range issues {
		if i.Code == code {
			return true
		}
	}
	return false
}
