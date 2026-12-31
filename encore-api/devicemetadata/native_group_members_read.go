package devicemetadata

import (
	"context"
	"database/sql"
	"net/http"
	"net/url"
	"unicode/utf8"

	"encore.dev"
	dg "github.com/ThingsPanel/thingspanel-common-components/pkg/devicegroup"
)

type NativeGroupMember struct {
	Device           NativeDevice `json:"device"`
	DirectMembership bool         `json:"directMembership"`
	MatchedGroupIDs  []string     `json:"matchedGroupIds"`
}
type NativeGroupMemberPage struct {
	Items    []NativeGroupMember `json:"items"`
	Page     int                 `json:"page"`
	PageSize int                 `json:"pageSize"`
	Total    int64               `json:"total"`
}
type NativeGroupMemberPageResponse struct {
	Data NativeGroupMemberPage `json:"data"`
	Meta RequestMeta           `json:"meta"`
}

func decodeNativeGroupMemberQuery(values url.Values) (nativeDeviceListQuery, error) {
	for key := range values {
		if key != "page" && key != "pageSize" && key != "search" && key != "includeDescendants" {
			return nativeDeviceListQuery{}, invalidGroupQuery("unsupported member query parameter")
		}
	}
	if utf8.RuneCountInString(values.Get("search")) > 128 {
		return nativeDeviceListQuery{}, invalidGroupQuery("search must contain at most 128 characters")
	}
	return decodeNativeDeviceListQuery(values)
}

func readNativeGroupMemberPage(ctx context.Context, identity nativeDeviceReadIdentity, groupID string, query nativeDeviceListQuery, requestID string) (*NativeGroupMemberPageResponse, error) {
	svc, who, err := currentGroups(identity.tenantID)
	if err != nil {
		return nil, err
	}
	items := []NativeGroupMember{}
	page, err := svc.ListMembersWithProjection(ctx, who, groupID, dg.Query{
		Page: query.page, PageSize: query.pageSize, Search: query.values.Get("search"), IncludeDescendants: query.includeDescendants,
	}, func(ctx context.Context, tx *sql.Tx, members []dg.Member) error {
		if err := requireNativeDeviceReadiness(ctx, tx, identity); err != nil {
			return err
		}
		if len(members) == 0 {
			return nil
		}
		ids := make([]string, len(members))
		for i, m := range members {
			ids[i] = m.Device.ID
		}
		filter := nativeDeviceBaseFilter(nativeDeviceReadIdentity{tenantID: identity.tenantID, deviceIDs: ids})
		rows, err := tx.QueryContext(ctx, "SELECT "+nativeDeviceSelectFields+nativeDeviceFromSQL+filter.Predicate(), filter.Args...)
		if err != nil {
			return wrapDBErr(err, "read group member devices failed")
		}
		defer rows.Close()
		devices := make(map[string]NativeDevice, len(ids))
		for rows.Next() {
			d, err := scanNativeDeviceRow(rows)
			if err != nil {
				return err
			}
			devices[d.ID] = *d
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, m := range members {
			d, ok := devices[m.Device.ID]
			if !ok {
				return dg.ErrUnavailable
			}
			items = append(items, NativeGroupMember{Device: d, DirectMembership: m.DirectMembership, MatchedGroupIDs: m.MatchedGroupIDs})
		}
		return nil
	})
	if err != nil {
		return nil, groupError(err)
	}
	return &NativeGroupMemberPageResponse{Data: NativeGroupMemberPage{Items: items, Page: page.Page, PageSize: page.PageSize, Total: int64(page.Total)}, Meta: RequestMeta{RequestID: requestID}}, nil
}

//encore:api auth raw method=GET path=/api/v2/device-groups/:groupID/members
func (s *Service) ListNativeDeviceGroupMembers(w http.ResponseWriter, r *http.Request) {
	requestID := newID()
	if _, err := groupPrincipalForRead(); err != nil {
		writeGroupReadProblem(w, requestID, r.URL.Path, err)
		return
	}
	identity, err := currentNativeDeviceReadIdentity()
	if err != nil {
		writeGroupReadProblem(w, requestID, r.URL.Path, err)
		return
	}
	groupID, err := nativeReadUUID(encore.CurrentRequest().PathParams.Get("groupID"))
	if err != nil {
		writeGroupReadProblem(w, requestID, r.URL.Path, err)
		return
	}
	values, err := parseNativeReadValues(r, []string{"page", "pageSize", "includeDescendants", "search"})
	if err != nil {
		writeGroupReadProblem(w, requestID, r.URL.Path, err)
		return
	}
	query, err := decodeNativeGroupMemberQuery(values)
	if err != nil {
		writeGroupReadProblem(w, requestID, r.URL.Path, err)
		return
	}
	result, err := readNativeGroupMemberPage(r.Context(), identity, groupID, query, requestID)
	if err != nil {
		writeGroupReadProblem(w, requestID, r.URL.Path, err)
		return
	}
	writeGroupReadJSON(w, requestID, r.URL.Path, http.StatusOK, "", result)
}
