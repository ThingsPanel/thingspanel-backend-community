package devicemetadata

import (
	"context"
	"net/http"

	"encore.dev"
	"encore.dev/beta/errs"
)

func readGroupsForNativeDevice(ctx context.Context, identity nativeDeviceReadIdentity, deviceID string, page, pageSize int, requestID string) (*DeviceGroupPageResponse, error) {
	if !identity.permits(deviceID) {
		return nil, &errs.Error{Code: errs.NotFound, Message: "device not found"}
	}

	svc, who, err := currentGroups(identity.tenantID)
	if err != nil {
		return nil, err
	}
	data, err := svc.GroupsForDevice(ctx, who, deviceID, page, pageSize)
	if err != nil {
		return nil, groupError(err)
	}
	return &DeviceGroupPageResponse{Data: data, Meta: RequestMeta{RequestID: requestID}}, nil
}

//encore:api auth raw method=GET path=/api/v2/devices/:deviceID/groups
func (s *Service) ListGroupsForNativeDevice(w http.ResponseWriter, r *http.Request) {
	requestID := newID()
	identity, err := currentNativeDeviceReadIdentity()
	if err != nil {
		writeGroupReadProblem(w, requestID, r.URL.Path, err)
		return
	}
	if _, err := groupPrincipalForRead(); err != nil {
		writeGroupReadProblem(w, requestID, r.URL.Path, err)
		return
	}
	deviceID, err := nativeReadUUID(encore.CurrentRequest().PathParams.Get("deviceID"))
	if err != nil {
		writeGroupReadProblem(w, requestID, r.URL.Path, err)
		return
	}
	values, err := parseNativeReadValues(r, []string{"page", "pageSize"})
	if err != nil {
		writeGroupReadProblem(w, requestID, r.URL.Path, err)
		return
	}
	query, err := decodeNativeDeviceListQuery(values)
	if err != nil {
		writeGroupReadProblem(w, requestID, r.URL.Path, err)
		return
	}
	result, err := readGroupsForNativeDevice(r.Context(), identity, deviceID, query.page, query.pageSize, requestID)
	if err != nil {
		writeGroupReadProblem(w, requestID, r.URL.Path, err)
		return
	}
	writeGroupReadJSON(w, requestID, r.URL.Path, http.StatusOK, "", result)
}
