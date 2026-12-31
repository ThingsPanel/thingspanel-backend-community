package devicemetadata

import (
	"cmp"
	"context"
	"database/sql"
	"slices"
	"testing"

	dg "github.com/ThingsPanel/thingspanel-common-components/pkg/devicegroup"
	v2 "github.com/ThingsPanel/thingspanel-common-components/pkg/devicegroup/v2"
)

const (
	createDeviceGroupOperation        = string(dg.Create)
	createDeviceGroupPath             = "/api/v2/device-groups"
	updateDeviceGroupOperation        = string(dg.Update)
	moveDeviceGroupOperation          = string(dg.Move)
	deleteDeviceGroupOperation        = string(dg.Delete)
	addDeviceGroupMembersOperation    = string(dg.Add)
	removeDeviceGroupMembersOperation = string(dg.Remove)
	maxDeviceGroupMembersPerRequest   = dg.MaxMembersPerChange
)

func createGroupLocation(id string) string { return createDeviceGroupPath + "/" + id }

type groupCreateResult = dg.Result
type UpdateDeviceGroupReq = dg.GroupChange
type SetGroupMembersReq = dg.Change
type CreateDeviceGroupReq struct {
	Name        string  `json:"name"`
	Description *string `json:"description"`
	ParentID    *string `json:"parentId"`
	SortOrder   int     `json:"sortOrder"`
}

type MoveDeviceGroupReq struct {
	ParentID                *string
	ExpectedResourceVersion int64
}

// Direct SQL tests use a tenant administrator fixture. Endpoint tests exercise
// the actual session and permissions. No test implements storage or replay.
func groupFixture(actor groupWritePrincipal) (*dg.Service, dg.Principal) {
	who := dg.Principal{TenantID: actor.tenantID, ActorID: actor.subjectID}
	return communityGroupService(func(_ context.Context, _ *sql.Tx, p dg.Principal, _ dg.Target) (dg.Decision, error) {
		return dg.Decision{Allowed: p == who, GroupScope: dg.Scope{Mode: dg.Tenant}, DeviceScope: dg.Scope{Mode: dg.Tenant}}, nil
	}), who
}
func readCommittedGroup(t *testing.T, ctx context.Context, actor groupWritePrincipal, r *dg.Result) DeviceGroupResponse {
	t.Helper()
	svc, who := groupFixture(actor)
	group, err := svc.GetGroup(ctx, who, r.GroupID)
	if err != nil || group.ResourceVersion != r.ResourceVersion || r.RequestID == "" {
		t.Fatalf("receipt %+v does not match committed group %+v: %v", r, group, err)
	}
	return DeviceGroupResponse{Data: group, Meta: RequestMeta{RequestID: r.RequestID}, ETag: dg.GroupETag(group)}
}
func groupReadETag(g DeviceGroup) string { return dg.GroupETag(g) }
func buildGroupReadTree(groups []DeviceGroup, root string, depth int) ([]GroupTreeNode, bool) {
	rows := slices.Clone(groups)
	slices.SortFunc(rows, func(a, b DeviceGroup) int {
		return cmp.Or(cmp.Compare(a.SortOrder, b.SortOrder), cmp.Compare(a.ID, b.ID))
	})
	return dg.BuildTree(rows, dg.TreeQuery{RootID: root, MaxDepth: depth}, func(g DeviceGroup) (string, *string) { return g.ID, g.ParentID })
}
func decodeUpdateDeviceGroupBody(body []byte) (dg.GroupChange, error) {
	g, _, err := v2.DecodeMutation(dg.Update, body)
	if err != nil {
		return g, err
	}
	return g, g.ValidateFields()
}
func decodeMoveDeviceGroupBody(body []byte) (dg.GroupChange, error) {
	g, _, err := v2.DecodeMutation(dg.Move, body)
	if err != nil {
		return g, err
	}
	return g, g.ValidateFields()
}
func decodeSetGroupMembersBody(body []byte) (dg.Change, error) {
	_, c, err := v2.DecodeMutation(dg.Add, body)
	if err == nil {
		c.DeviceIDs, err = dg.NormalizeMembers(c.DeviceIDs, c.ExpectedGroupVersion)
	}
	return c, err
}
func changeGroupFixture(ctx context.Context, actor groupWritePrincipal, change dg.GroupChange) (*dg.Result, error) {
	svc, who := groupFixture(actor)
	result, err := svc.ChangeGroup(ctx, who, change)
	return &result, groupError(err)
}
func createDeviceGroupIdempotently(ctx context.Context, actor groupWritePrincipal, key string, req *CreateDeviceGroupReq, requestID string) (*dg.Result, error) {
	return changeGroupFixture(ctx, actor, dg.GroupChange{Operation: dg.Create, RequestID: requestID, Key: key, ParentSet: true, ParentID: req.ParentID, Name: &req.Name, Description: req.Description, SortOrder: &req.SortOrder})
}
func updateDeviceGroupIdempotently(ctx context.Context, actor groupWritePrincipal, id, key, etag string, req *UpdateDeviceGroupReq, requestID string) (*dg.Result, error) {
	change := *req
	change.Operation, change.GroupID, change.Key, change.IfMatch, change.RequestID = dg.Update, id, key, etag, requestID
	return changeGroupFixture(ctx, actor, change)
}
func moveDeviceGroupIdempotently(ctx context.Context, actor groupWritePrincipal, id, key string, req *MoveDeviceGroupReq, requestID string) (*dg.Result, error) {
	return changeGroupFixture(ctx, actor, dg.GroupChange{Operation: dg.Move, GroupID: id, RequestID: requestID, Key: key, ParentSet: true, ParentID: req.ParentID, ExpectedVersion: req.ExpectedResourceVersion})
}
func deleteDeviceGroupIdempotently(ctx context.Context, actor groupWritePrincipal, id, key, etag, requestID string) (*dg.Result, error) {
	return changeGroupFixture(ctx, actor, dg.GroupChange{Operation: dg.Delete, GroupID: id, RequestID: requestID, Key: key, IfMatch: etag})
}
func setDeviceGroupMembersIdempotently(ctx context.Context, actor groupWritePrincipal, id, key string, req *SetGroupMembersReq, op, requestID string) (*dg.Result, error) {
	change := *req
	change.Operation, change.GroupID, change.Key, change.RequestID = dg.Operation(op), id, key, requestID
	svc, who := groupFixture(actor)
	r, err := svc.ChangeMembers(ctx, who, change)
	return &r, groupError(err)
}
