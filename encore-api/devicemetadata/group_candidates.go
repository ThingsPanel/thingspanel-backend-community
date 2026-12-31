package devicemetadata

import (
	"context"
	"database/sql"
	"net/http"

	"encore.app/internal/authz"
	"encore.app/l1-access/authn"
	"encore.dev/beta/errs"
	dg "github.com/ThingsPanel/thingspanel-common-components/pkg/devicegroup"
	v2 "github.com/ThingsPanel/thingspanel-common-components/pkg/devicegroup/v2"
)

// Only candidate selection is allowed through this adapter. Registration and
// membership mutations keep their own transaction and authorization checks.
func candidateAccess(identity nativeDeviceWriteIdentity) dg.ResolveGroupAccess {
	return func(_ context.Context, _ *sql.Tx, who dg.Principal, target dg.Target) (dg.Decision, error) {
		if who.TenantID != identity.tenantID || who.ActorID != identity.subjectID ||
			!identity.canWriteGroups || (target.Operation != dg.List && target.Operation != dg.ListCandidates) {
			return dg.Decision{}, nil
		}
		scope := dg.Scope{Mode: dg.Tenant}
		if len(identity.deviceIDs) > 0 {
			scope = dg.Scope{Mode: dg.IDs, IDs: identity.deviceIDs}
		}
		return dg.Decision{Allowed: true, GroupScope: dg.Scope{Mode: dg.Tenant}, DeviceScope: scope}, nil
	}
}

//encore:api auth raw method=GET path=/api/v2/device-groups/:groupID/member-candidates
func (s *Service) ListDeviceGroupCandidates(w http.ResponseWriter, r *http.Request) {
	id := newID()
	identity, err := currentNativeDeviceWriteIdentity(false)
	if err == nil && (!identity.canWriteGroups || !authz.Can(authn.CurrentData(), "group", "read")) {
		err = &errs.Error{Code: errs.PermissionDenied, Message: "group read and membership write permissions required"}
	}
	if err != nil {
		writeGroupReadProblem(w, id, r.URL.Path, err)
		return
	}
	service := dg.New(db.Stdlib(), candidateAccess(identity))
	v2.New(service, func(*http.Request) (dg.Principal, string, error) {
		return dg.Principal{TenantID: identity.tenantID, ActorID: identity.subjectID}, id, nil
	}).ServeHTTP(w, r)
}
