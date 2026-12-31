package devicemetadata

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"encore.app/internal/authz"
	"encore.app/l1-access/authn"

	"encore.dev/beta/errs"
	dg "github.com/ThingsPanel/thingspanel-common-components/pkg/devicegroup"
	"github.com/google/uuid"
)

const maxDeviceGroupDepth = dg.MaxGroupDepth

type DeviceGroup = dg.Group
type DeviceGroupPage = dg.GroupPage
type GroupTree = dg.GroupTree
type GroupTreeNode = dg.GroupTreeNode
type RequestMeta struct {
	RequestID string `json:"requestId"`
}
type DeviceGroupResponse struct {
	Data DeviceGroup `json:"data"`
	Meta RequestMeta `json:"meta"`
	ETag string      `json:"-" header:"ETag"`
}
type DeviceGroupPageResponse struct {
	Data DeviceGroupPage `json:"data"`
	Meta RequestMeta     `json:"meta"`
}
type GroupTreeResponse struct {
	Data GroupTree   `json:"data"`
	Meta RequestMeta `json:"meta"`
	ETag string      `json:"-" header:"ETag"`
}

type ListDeviceGroupsReq struct {
	Page        string `query:"page"`
	PageSize    string `query:"pageSize"`
	ParentID    string `query:"parentId"`
	RootOnly    bool   `query:"rootOnly"`
	Search      string `query:"search"`
	Sort        string `query:"sort"`
	SummaryOnly bool   `query:"summaryOnly"`
}

func normalizeDeviceGroupPagination(pageValue, pageSizeValue string) (int, int, error) {
	page, pageSize := 1, 20
	if pageValue != "" {
		parsed, err := strconv.Atoi(pageValue)
		if err != nil {
			return 0, 0, &errs.Error{Code: errs.InvalidArgument, Message: "page must be an integer"}
		}
		page = parsed
	}
	if pageSizeValue != "" {
		parsed, err := strconv.Atoi(pageSizeValue)
		if err != nil {
			return 0, 0, &errs.Error{Code: errs.InvalidArgument, Message: "pageSize must be an integer"}
		}
		pageSize = parsed
	}
	if page < 1 || page > 1_000_000 {
		return 0, 0, &errs.Error{Code: errs.InvalidArgument, Message: "page must be between 1 and 1000000"}
	}
	if pageSize < 1 || pageSize > 100 {
		return 0, 0, &errs.Error{Code: errs.InvalidArgument, Message: "pageSize must be between 1 and 100"}
	}
	return page, pageSize, nil
}

type DeviceGroupTreeReq struct {
	RootID   string `query:"rootId"`
	MaxDepth string `query:"maxDepth"`
}

func normalizeDeviceGroupMaxDepth(raw string) (int, error) {
	if raw == "" {
		return maxDeviceGroupDepth, nil
	}
	depth, err := strconv.Atoi(raw)
	if err != nil || depth < 1 || depth > maxDeviceGroupDepth {
		return 0, &errs.Error{Code: errs.InvalidArgument, Message: "maxDepth must be between 1 and 32"}
	}
	return depth, nil
}

func groupPrincipalForRead() (string, error) {
	tenantID, err := mustTenantID()
	if err != nil {
		return "", err
	}
	data := authn.CurrentData()
	if data == nil {
		return "", &errs.Error{Code: errs.Unauthenticated, Message: "missing authenticated principal"}
	}
	if authz.Can(data, "group", "read") {
		return tenantID, nil
	}
	return "", &errs.Error{Code: errs.PermissionDenied, Message: "role is not authorized to read device groups"}
}

func normalizeDeviceGroupID(raw string, optional bool) (string, error) {
	if raw == "" && optional {
		return "", nil
	}
	parsed, err := uuid.Parse(raw)
	if err != nil || strings.TrimSpace(raw) != raw {
		return "", &errs.Error{Code: errs.InvalidArgument, Message: "group ID must be a UUID"}
	}
	return parsed.String(), nil
}
func groupTreeETag(tree GroupTree) string { return groupJSONETag(tree) }

func groupJSONETag(value any) string {
	encoded, _ := json.Marshal(value)
	digest := sha256.Sum256(encoded)
	return `"sha256-` + hex.EncodeToString(digest[:]) + `"`
}

func groupError(err error) error {
	if err == nil {
		return nil
	}
	code := errs.Unavailable
	switch {
	case errors.Is(err, dg.ErrStaleVersion), errors.Is(err, dg.ErrHierarchy):
		code = errs.FailedPrecondition
	case errors.Is(err, dg.ErrInvalid), errors.Is(err, dg.ErrDepthLimit):
		code = errs.InvalidArgument
	case errors.Is(err, dg.ErrNotFound):
		code = errs.NotFound
	case errors.Is(err, dg.ErrDenied):
		code = errs.PermissionDenied
	case errors.Is(err, dg.ErrConflict):
		code = errs.AlreadyExists
	case errors.Is(err, dg.ErrPrecondition):
		code = errs.FailedPrecondition
	case !errors.Is(err, dg.ErrUnavailable):
		return err
	}
	return errs.B().Code(code).Msg("device group request failed").Cause(err).Err()
}

// The host supplies verified identity and policy. The component checks
// operation-specific permissions, target IDs and receipt replay in its transaction.
func currentGroups(tenant string) (*dg.Service, dg.Principal, error) {
	data := authn.CurrentData()
	if data == nil || normalizePrincipalID(data.TenantID) != normalizePrincipalID(tenant) || strings.TrimSpace(data.UserID) == "" {
		return nil, dg.Principal{}, &errs.Error{Code: errs.Unauthenticated, Message: "missing group subject"}
	}
	who := dg.Principal{TenantID: normalizePrincipalID(tenant), ActorID: strings.TrimSpace(data.UserID)}
	scope := dg.Scope{Mode: dg.Tenant}
	if len(data.AuthorizedDeviceIDs) > 0 {
		scope.Mode = dg.IDs
		for _, raw := range data.AuthorizedDeviceIDs {
			id, err := nativeReadUUID(raw)
			if err != nil {
				return nil, dg.Principal{}, &errs.Error{Code: errs.Unauthenticated, Message: "invalid device scope"}
			}
			scope.IDs = append(scope.IDs, id)
		}
	}
	access := dg.ComposeAccess(func(_ context.Context, _ *sql.Tx, subject dg.Principal, resource, action string) (bool, error) {
		return subject == who && authz.Can(data, resource, action), nil
	}, func(_ context.Context, _ *sql.Tx, _ dg.Principal, _ dg.Target) (dg.Decision, error) {
		return dg.Decision{Allowed: true, GroupScope: dg.Scope{Mode: dg.Tenant}, DeviceScope: scope}, nil
	})
	return communityGroupService(access), who, nil
}

func communityGroupService(access dg.ResolveGroupAccess) *dg.Service {
	// Community has no commercial group authorization bindings to revoke.
	return dg.New(db.Stdlib(), access, dg.WithGroupRevocation(func(context.Context, *sql.Tx, dg.Principal, string) error { return nil }))
}

func (s *Service) listDeviceGroups(ctx context.Context, req *ListDeviceGroupsReq, requestID string) (*DeviceGroupPageResponse, error) {
	tenant, err := groupPrincipalForRead()
	if err != nil {
		return nil, err
	}
	if req == nil {
		req = &ListDeviceGroupsReq{}
	}
	page, size, err := normalizeDeviceGroupPagination(req.Page, req.PageSize)
	if err != nil {
		return nil, err
	}
	parent, err := normalizeDeviceGroupID(req.ParentID, true)
	if err != nil {
		return nil, err
	}
	svc, who, err := currentGroups(tenant)
	if err != nil {
		return nil, err
	}
	data, err := svc.ListGroups(ctx, who, dg.GroupQuery{Page: page, PageSize: size, ParentID: parent, RootOnly: req.RootOnly, Sort: req.Sort, Search: strings.TrimSpace(req.Search), SummaryOnly: req.SummaryOnly})
	if err != nil {
		return nil, groupError(err)
	}
	return &DeviceGroupPageResponse{Data: data, Meta: RequestMeta{RequestID: requestID}}, nil
}

func (s *Service) getDeviceGroup(ctx context.Context, groupID, requestID string) (*DeviceGroupResponse, error) {
	tenant, err := groupPrincipalForRead()
	if err != nil {
		return nil, err
	}
	svc, who, err := currentGroups(tenant)
	if err != nil {
		return nil, err
	}
	group, err := svc.GetGroup(ctx, who, groupID)
	if err != nil {
		return nil, groupError(err)
	}
	return &DeviceGroupResponse{Data: group, Meta: RequestMeta{RequestID: requestID}, ETag: dg.GroupETag(group)}, nil
}
func (s *Service) getDeviceGroupTree(ctx context.Context, req *DeviceGroupTreeReq, requestID string) (*GroupTreeResponse, error) {
	tenantID, err := groupPrincipalForRead()
	if err != nil {
		return nil, err
	}
	if req == nil {
		req = &DeviceGroupTreeReq{}
	}
	rootID, err := normalizeDeviceGroupID(req.RootID, true)
	if err != nil {
		return nil, err
	}
	depth, err := normalizeDeviceGroupMaxDepth(req.MaxDepth)
	if err != nil {
		return nil, err
	}

	svc, who, err := currentGroups(tenantID)
	if err != nil {
		return nil, err
	}
	tree, err := svc.Tree(ctx, who, dg.TreeQuery{RootID: rootID, MaxDepth: depth})
	if err != nil {
		return nil, groupError(err)
	}
	return &GroupTreeResponse{Data: tree, Meta: RequestMeta{RequestID: requestID}, ETag: groupTreeETag(tree)}, nil
}
