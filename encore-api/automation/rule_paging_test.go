package automation

import (
	"encore.app/automation/domain"
	"encore.app/automation/runtime"
	"encore.app/automation/store"
	"testing"
)

func (e *testEnv) createListRule(name string, kind domain.RuleKind) *store.Rule {
	e.t.Helper()
	def := domain.Definition{
		Kind:  kind,
		Mode:  domain.ModeSingle,
		Scope: domain.ScopeRule,
		Targets: domain.TargetSpec{
			DeviceIDs: []string{e.dev1},
		},
		Steps: []domain.Step{{
			Kind: domain.StepAction, Action: "attribute", Identifier: "switch", Value: "1",
		}},
	}
	if kind == domain.KindAutomation {
		def.Trigger = domain.Trigger{Groups: []domain.Group{{Conditions: []domain.Condition{{
			Source: "self", Signal: domain.SignalTelemetry, Key: "temperature",
			Operator: domain.OpGt, Value: "30",
		}}}}}
	}
	def.Normalize()
	if err := domain.Validate(&def); err != nil {
		e.t.Fatalf("test rule %q is invalid: %v", name, err)
	}
	rule := &store.Rule{
		ID: runtime.NewID(), TenantID: serviceTestTenant, Name: name, Kind: def.Kind,
		Enabled: true, Definition: def, DefinitionHash: domain.DefinitionHash(def),
	}
	if err := e.st.CreateRule(e.ctx(), rule); err != nil {
		e.t.Fatalf("create rule %q: %v", name, err)
	}
	stored, err := e.st.GetRule(e.ctx(), serviceTestTenant, rule.ID)
	if err != nil {
		e.t.Fatalf("reload rule %q: %v", name, err)
	}
	return stored
}

func TestTheListTotalCountsEveryMatchNotThePage(t *testing.T) {
	e := newAuthenticatedServiceEnv(t)
	// The service-layer tests share one tenant, so the assertion is a delta: a
	// total that merely equals the page size is the defect, whatever the base is.
	base, err := e.svc().ListRules(e.ctx(), &ListRulesRequest{Limit: 1})
	if err != nil {
		t.Fatalf("baseline: %v", err)
	}
	for i := 0; i < 3; i++ {
		e.createListRule("规则 "+string(rune('A'+i)), domain.KindScene)
	}

	res, err := e.svc().ListRules(e.ctx(), &ListRulesRequest{Limit: 1})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(res.Rules) != 1 {
		t.Fatalf("limit=1 must return one row, got %d", len(res.Rules))
	}
	if res.Total != base.Total+3 {
		t.Fatalf("total must count every match: %d -> %d, want %d (page size is %d)",
			base.Total, res.Total, base.Total+3, len(res.Rules))
	}
	if res.Total <= len(res.Rules) {
		t.Fatalf("total (%d) must exceed the page (%d)", res.Total, len(res.Rules))
	}
}

func TestTheCountFollowsTheSameFilterAsThePage(t *testing.T) {
	e := newAuthenticatedServiceEnv(t)
	base, err := e.svc().ListRules(e.ctx(), &ListRulesRequest{Kind: "scene", Limit: 1})
	if err != nil {
		t.Fatalf("baseline: %v", err)
	}
	e.createListRule("场景一", domain.KindScene)
	e.createListRule("场景二", domain.KindScene)
	e.createListRule("联动一", domain.KindAutomation)

	res, err := e.svc().ListRules(e.ctx(), &ListRulesRequest{Kind: "scene", Limit: 1})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if res.Total != base.Total+2 {
		t.Fatalf("the count must apply the same kind filter as the page: %d -> %d, want %d",
			base.Total, res.Total, base.Total+2)
	}
	if len(res.Rules) != 1 || res.Rules[0].Kind != "scene" {
		t.Fatalf("the page must be scenes only, got %+v", res.Rules)
	}
}
