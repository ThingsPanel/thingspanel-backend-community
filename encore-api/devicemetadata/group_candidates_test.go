package devicemetadata

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"encore.app/l1-access/authn"
	"encore.dev/beta/auth"
	"encore.dev/et"
	dg "github.com/ThingsPanel/thingspanel-common-components/pkg/devicegroup"
	"github.com/google/uuid"
)

func TestCandidateAccessRetainsDeviceScope(t *testing.T) {
	id := nativeDeviceWriteIdentity{nativeDeviceReadIdentity: nativeDeviceReadIdentity{tenantID: "tenant", deviceIDs: []string{"assigned"}}, subjectID: "me", canWriteGroups: true}
	who := dg.Principal{TenantID: "tenant", ActorID: "me"}
	for _, op := range []dg.Operation{dg.List, dg.ListCandidates} {
		d, err := candidateAccess(id)(context.Background(), nil, who, dg.Target{Operation: op})
		if err != nil || !d.Allowed || d.DeviceScope.Mode != dg.IDs || len(d.DeviceScope.IDs) != 1 || d.DeviceScope.IDs[0] != "assigned" {
			t.Fatalf("%s: %+v %v", op, d, err)
		}
	}
	checkDenied := func(p dg.Principal, op dg.Operation) {
		t.Helper()
		d, _ := candidateAccess(id)(context.Background(), nil, p, dg.Target{Operation: op})
		if d.Allowed {
			t.Fatal("unexpected candidate access", op)
		}
	}
	checkDenied(who, dg.Add)
	checkDenied(dg.Principal{TenantID: "other", ActorID: "me"}, dg.ListCandidates)
	checkDenied(dg.Principal{TenantID: "tenant", ActorID: "other"}, dg.ListCandidates)
	id.canWriteGroups = false
	checkDenied(who, dg.ListCandidates)
}

func TestCandidateEndpointScopesBeforePagination(t *testing.T) {
	requireDeviceGroupPostgres(t)
	ctx := context.Background()
	f := seedNativeDeviceReadFixture(t, ctx)
	// The first device is already in the parent group. The second is a
	// child member only and may still be added directly to its parent.
	request := func(role string, scope []string, status int) dg.CandidatePage {
		t.Helper()
		data := &authn.Data{UserID: uuid.NewString(), TenantID: f.tenantA, Roles: []string{role}, AuthorizedDeviceIDs: scope}
		et.OverrideAuthInfo(auth.UID(data.UserID), data)
		defer et.OverrideAuthInfo("", nil)
		r := httptest.NewRequest(http.MethodGet, "/api/v2/device-groups/"+f.rootGroup+"/member-candidates?page=1&pageSize=1", nil)
		w := httptest.NewRecorder()
		(&Service{}).ListDeviceGroupCandidates(w, r)
		if w.Code != status {
			t.Fatalf("candidates: %d %s", w.Code, w.Body.String())
		}
		var result struct {
			Data dg.CandidatePage
			Meta RequestMeta
		}
		if status == 200 && (json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Meta.RequestID == "") {
			t.Fatalf("bad response %s", w.Body.String())
		}
		return result.Data
	}
	// An unconverted device outside the caller's scope must not block the
	// page. In scope, it must fail closed like the native device list.
	oldID := uuid.NewString()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := insertNativeReadDevice(ctx, tx, f.tenantA, oldID, "old-1", "", "{}", true); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	request("TENANT_ADMIN", []string{oldID}, http.StatusServiceUnavailable)
	page := request("TENANT_ADMIN", []string{f.devices[0], f.devices[1], f.tenantBDevice}, http.StatusOK)
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != f.devices[1] || page.Items[0].Name == "" || page.Items[0].DeviceNumber == "" {
		t.Fatalf("wrong scoped candidates: %+v", page)
	}
	request("TENANT_USER", f.devices, http.StatusForbidden)
}
