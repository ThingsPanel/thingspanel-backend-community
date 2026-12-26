package devicemetadata

import (
	"context"
	"encore.dev/beta/errs"
	"math"
	"strings"
	"testing"
	"time"
)

func calcTestDefinition() CalcDefinition {
	return CalcDefinition{Operation: "difference", Expression: "A-B", Unit: "g/L", Output: "TELEMETRY", Key: "salinity_delta",
		Inputs: []CalcInput{{"TELEMETRY", "槽α_89", "g/L"}, {"ATTRIBUTE", "z17", "g/L"}}}
}

func TestCalcArithmeticSafetyAndDirection(t *testing.T) {
	d := calcTestDefinition()
	a, b, zero := 7.0, 12.0, 0.0
	require := func(want float64, values ...*float64) {
		t.Helper()
		result := calcEvaluate(d, values)
		if result.Quality != "GOOD" || result.Value == nil || math.Abs(*result.Value-want) > 1e-10 {
			t.Fatalf("%s: %+v", d.Expression, result)
		}
	}
	require(-5, &a, &b)
	require(5, &b, &a)
	require(0, &a, &a)
	d.Operation, d.Expression, d.Unit = "ratio", "A/B*100", "%"
	require(7.0/12*100, &a, &b)
	if r := calcEvaluate(d, []*float64{&b, &zero}); r.Quality != "ERROR" || r.Value != nil || !strings.Contains(r.Reason, "分母") {
		t.Fatalf("division: %+v", r)
	}
	d.Operation, d.Expression = "custom", "-(A + B * 2) / 1e1 + 2.5"
	require(-0.6, &a, &b)
	d.Expression = "A/B/B"
	require(7.0/12/12, &a, &b)
	for _, expr := range []string{"A+B;1", "A + 0x2+B", "A + C", "A B", "(A+B", "abs(A)+B", "A+", "A+B+1e999", "A+1", strings.Repeat("(", 17) + "A+B" + strings.Repeat(")", 17), "A" + strings.Repeat("+B", 65)} {
		d.Expression = expr
		if validateCalculation(d) == nil {
			t.Fatalf("accepted %q", expr)
		}
	}
	d.Expression = "A*1e308+B"
	if r := calcEvaluate(d, []*float64{&a, &b}); r.Value != nil || r.Quality != "ERROR" {
		t.Fatalf("overflow: %+v", r)
	}
	d.Inputs[1].Unit = "mg/L"
	for _, op := range []string{"custom", "difference", "ratio", "dc_power", "temperature_delta"} {
		d.Operation, d.Expression = op, "A-B"
		if validateCalculation(d) == nil {
			t.Fatalf("mixed units accepted: %v", d)
		}
	}
	d.Operation, d.Expression, d.Unit = "conversion", "A*1000-10", "mg/L"
	d.Inputs = d.Inputs[:1]
	require(6990, &a)
}

func TestCalcCurrentQuality(t *testing.T) {
	d := calcTestDefinition()
	now := time.Now()
	a, b := 1.0, 4.0
	k := calcSource{"TELEMETRY", "槽α_89"}
	s := calcSnapshot{{"ATTRIBUTE", "z17"}: {&b, now.Add(-time.Hour)}}
	if r := calcCurrent(d, s, now); r.Quality != "WAITING" || r.Value != nil {
		t.Fatal(r)
	}
	for _, tc := range []struct {
		age     time.Duration
		quality string
		value   *float64
	}{
		{5 * time.Minute, "GOOD", &a}, {5*time.Minute + time.Millisecond, "STALE", &a}, {-2 * time.Minute, "ERROR", &a}, {0, "ERROR", nil},
	} {
		s[k] = calcSample{tc.value, now.Add(-tc.age)}
		r := calcCurrent(d, s, now)
		if r.Quality != tc.quality || (r.Value == nil) != (tc.quality != "GOOD") {
			t.Fatal(r)
		}
	}
}

func TestCalcGroupScopeAndRetry(t *testing.T) {
	d := calcTestDefinition()
	now := time.Now()
	members := []calcMember{}
	snapshots := map[string]calcSnapshot{}
	for i, v := range []float64{4, 3, 5} {
		id := string(rune('a' + i))
		m := calcMember{id: id, external: id, direct: i == 0, memberships: 1, definitions: map[calcReference]CalcDefinition{{"m", d.Key}: d}}
		if i == 1 {
			m.memberships = 2
		}
		members = append(members, m)
		zero := 0.0
		snapshots[id] = calcSnapshot{{"TELEMETRY", "槽α_89"}: {&v, now}, {"ATTRIBUTE", "z17"}: {&zero, now}}
	}
	req := CalcGroupRequest{Save: true, ModelID: "m", Key: d.Key, Name: "浓差", Method: "sum"}
	if r := calcSummarize(req, members, snapshots, now); r.Expected != 1 || r.Memberships != 1 || r.Valid != 1 || *r.Value != 4 {
		t.Fatal(r)
	}
	req.IncludeDescendants = true
	scope := calcScope(members, true)
	if scope.Expected != 3 || scope.Memberships != 4 || len(scope.Fields) != 1 {
		t.Fatal(scope)
	}
	if insert, err := calcValidateGroup(req, scope, []CalcGroupRequest{req}); err != nil || insert {
		t.Fatal("retry failed", err)
	}
	other := req
	other.IncludeDescendants = false
	if _, err := calcValidateGroup(req, scope, []CalcGroupRequest{other}); err == nil {
		t.Fatal("scope silently replaced")
	}
	for op, want := range map[string]float64{"sum": 12, "avg": 4, "max": 5, "min": 3, "count": 3} {
		req.Method = op
		r := calcSummarize(req, members, snapshots, now)
		if r.Quality != "GOOD" || r.Expected != 3 || r.Valid != 3 || r.Memberships != 4 || *r.Value != want {
			t.Fatal(r)
		}
	}
	req.Method = "sum"
	delete(snapshots, "c")
	if r := calcSummarize(req, members, snapshots, now); r.Quality != "PARTIAL" || r.Valid != 2 || r.Expected != 3 || *r.Value != 7 {
		t.Fatal(r)
	}
	members[1].definitions = nil
	if r := calcSummarize(req, members, snapshots, now); r.Quality != "PARTIAL" || r.Valid != 1 || r.Expected != 3 || *r.Value != 4 {
		t.Fatal(r)
	}
	if r := calcSummarize(req, members, nil, now); r.Quality != "WAITING" || r.Value != nil {
		t.Fatal(r)
	}
}

// Exercise the recursive SQL itself. A member with no bound field must remain
// in coverage, and partial permissions must reject rather than shrink the set.
func TestCalcGroupSQLHierarchyAndScope(t *testing.T) {
	requireDeviceGroupPostgres(t)
	ctx := context.Background()
	tenant := testTenantID()
	id := nativeDeviceReadIdentity{tenantID: tenant}
	tx, err := beginTenantGroupTx(ctx, tenant, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, e := tx.ExecContext(ctx, q, args...); e != nil {
			t.Fatal(e)
		}
	}
	root, mid, leaf := newID(), newID(), newID()
	for _, g := range []struct {
		id     string
		parent any
	}{{root, nil}, {mid, root}, {leaf, mid}} {
		exec(`INSERT INTO device_groups(tenant_id,id,parent_id,name,created_by,updated_by) VALUES ($1,$2,$3,$4,'test','test')`, tenant, g.id, g.parent, g.id)
	}
	a, b := newID(), newID()
	exec(`INSERT INTO devices(tenant_id,id) VALUES ($1,$2),($1,$3)`, tenant, a, b)
	exec(`INSERT INTO device_group_members(tenant_id,group_id,device_id,created_by)
 VALUES ($1,$2,$5,'test'),($1,$3,$6,'test'),($1,$4,$5,'test')`, tenant, root, mid, leaf, a, b)
	check := func(group string, all bool, want, links int) {
		t.Helper()
		members, e := calcMembers(ctx, tx, id, group, true, all)
		if e != nil {
			t.Fatal(e)
		}
		out := calcScope(members, all)
		if out.Expected != want || out.Memberships != links {
			t.Fatalf("group %s all=%v: %+v", group, all, out)
		}
	}
	check(root, false, 1, 1)
	check(root, true, 2, 3)
	check(mid, true, 2, 2)
	check(leaf, true, 1, 1)
	id.deviceIDs = []string{a}
	if _, e := calcMembers(ctx, tx, id, root, true, true); errs.Code(e) != errs.PermissionDenied {
		t.Fatalf("partial read: %v", e)
	}
	id = nativeDeviceReadIdentity{tenantID: testTenantID()}
	check(root, true, 0, 0)
}

func TestCalcQuotientScale(t *testing.T) {
	d := calcTestDefinition()
	d.Operation = "custom"
	d.Inputs[0].Unit = "mL"
	d.Inputs[1].Unit = "min"
	for _, tc := range []struct {
		expr, unit string
		valid      bool
	}{
		{"A / B", "L/min", false},
		{"( A ) / ( B )", "L / min", false},
		{"A / B", "mL / min", true},
		{"B/A", "min/mL", true},
		{"A/1000/B", "L/min", true},
	} {
		d.Expression, d.Unit = tc.expr, tc.unit
		if err := validateCalculation(d); (err == nil) != tc.valid {
			t.Fatalf("%s %s %v", tc.expr, tc.unit, err)
		}
	}
	a, b := 2500.0, 2.0
	if r := calcEvaluate(d, []*float64{&a, &b}); r.Value == nil || *r.Value != 1.25 {
		t.Fatal(r)
	}
}
