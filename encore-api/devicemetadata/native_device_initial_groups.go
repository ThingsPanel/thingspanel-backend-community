package devicemetadata

import (
	"context"

	"encore.app/pkg/dbx"

	"encore.dev/beta/errs"
	"github.com/ThingsPanel/thingspanel-common-components/pkg/devicegroup"
	"github.com/google/uuid"
)

func initialGroups(requested NativeDeviceField[[]string], canWriteGroups bool) (devicegroup.InitialGroups, error) {
	if requested.Null {
		return nil, invalidGroupQuery("initialGroupIds must be an array when supplied")
	}
	if requested.Present && len(requested.Value) == 0 {
		return []string{}, nil
	}
	if !requested.Present && !canWriteGroups {
		return []string{}, nil
	}
	if requested.Present && !canWriteGroups {
		return nil, &errs.Error{Code: errs.PermissionDenied, Message: "group membership write permission is required"}
	}

	var canonical []string
	if requested.Present {
		ids, err := devicegroup.NormalizeRegistrationGroups(requested.Value)
		if err != nil {
			return nil, invalidGroupQuery(err.Error())
		}
		canonical = ids
	}

	return canonical, nil
}

func authorizeInitialGroups(_ context.Context, _ dbx.Tx, _ devicegroup.Principal, target devicegroup.Target) (devicegroup.Decision, error) {
	// initialGroups already verified the caller can assign these destinations.
	return devicegroup.Decision{Allowed: target.Operation == devicegroup.AssignInitial, GroupScope: devicegroup.Scope{Mode: devicegroup.Tenant}, DeviceScope: devicegroup.Scope{Mode: devicegroup.Tenant}}, nil
}

// Device registration requires the canonical native tenant and a live
// transaction. The shared resolver also verifies the SQL tenant setting.
func registrationPrincipal(tx dbx.Tx, tenantID, actorID string) (devicegroup.Principal, error) {
	parsed, err := uuid.Parse(tenantID)
	if err != nil || parsed == uuid.Nil || parsed.String() != tenantID {
		return devicegroup.Principal{}, &errs.Error{Code: errs.Unauthenticated}
	}
	if tx == nil {
		return devicegroup.Principal{}, &errs.Error{Code: errs.Internal}
	}

	return devicegroup.Principal{TenantID: tenantID, ActorID: actorID}, nil
}
