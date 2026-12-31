package devicemetadata

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"encore.app/internal/nativehttp"

	"encore.dev"
	"encore.dev/beta/errs"
)

// GroupProblem is the public problem envelope for device-group read routes.
type GroupProblem = nativehttp.Problem

//encore:api auth raw method=GET path=/api/v2/device-groups
func (s *Service) ListDeviceGroups(w http.ResponseWriter, r *http.Request) {
	requestID := newID()
	query, err := parseGroupReadQuery(r, "page", "pageSize", "parentId", "rootOnly", "search", "sort", "summaryOnly")
	if err != nil {
		writeGroupReadProblem(w, requestID, r.URL.Path, err)
		return
	}
	for _, key := range []string{"rootOnly", "summaryOnly"} {
		if value := query.Get(key); value != "" && value != "true" && value != "false" {
			writeGroupReadProblem(w, requestID, r.URL.Path, invalidGroupQuery(key+" must be true or false"))
			return
		}
	}
	req := &ListDeviceGroupsReq{
		Page: query.Get("page"), PageSize: query.Get("pageSize"), ParentID: query.Get("parentId"),
		RootOnly: query.Get("rootOnly") == "true", Search: query.Get("search"), Sort: query.Get("sort"),
		SummaryOnly: query.Get("summaryOnly") == "true",
	}
	response, err := s.listDeviceGroups(r.Context(), req, requestID)
	if err != nil {
		writeGroupReadProblem(w, requestID, r.URL.Path, err)
		return
	}
	writeGroupReadJSON(w, requestID, r.URL.Path, http.StatusOK, "", response)
}

//encore:api auth raw method=GET path=/api/v2/device-groups/:groupID
func (s *Service) GetDeviceGroup(w http.ResponseWriter, r *http.Request) {
	requestID := newID()
	if _, err := parseGroupReadQuery(r); err != nil {
		writeGroupReadProblem(w, requestID, r.URL.Path, err)
		return
	}
	groupID := encore.CurrentRequest().PathParams.Get("groupID")
	response, err := s.getDeviceGroup(r.Context(), groupID, requestID)
	if err != nil {
		writeGroupReadProblem(w, requestID, r.URL.Path, err)
		return
	}
	writeGroupReadJSON(w, requestID, r.URL.Path, http.StatusOK, response.ETag, response)
}

//encore:api auth raw method=GET path=/api/v2/device-group-tree
func (s *Service) GetDeviceGroupTree(w http.ResponseWriter, r *http.Request) {
	requestID := newID()
	query, err := parseGroupReadQuery(r, "rootId", "maxDepth")
	if err != nil {
		writeGroupReadProblem(w, requestID, r.URL.Path, err)
		return
	}
	maxDepth := ""
	if raw, ok := query["maxDepth"]; ok {
		if _, err := strconv.Atoi(raw[0]); err != nil {
			writeGroupReadProblem(w, requestID, r.URL.Path, invalidGroupQuery("maxDepth must be an integer between 1 and 32"))
			return
		}
		maxDepth = raw[0]
	}
	req := &DeviceGroupTreeReq{RootID: query.Get("rootId"), MaxDepth: maxDepth}
	response, err := s.getDeviceGroupTree(r.Context(), req, requestID)
	if err != nil {
		writeGroupReadProblem(w, requestID, r.URL.Path, err)
		return
	}
	writeGroupReadJSON(w, requestID, r.URL.Path, http.StatusOK, response.ETag, response)
}

func parseGroupReadQuery(r *http.Request, allowed ...string) (url.Values, error) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, invalidGroupQuery("malformed query string")
	}
	allowlist := make(map[string]struct{}, len(allowed))
	for _, key := range allowed {
		allowlist[key] = struct{}{}
	}
	for key, items := range values {
		if _, ok := allowlist[key]; !ok {
			return nil, invalidGroupQuery("unsupported query parameter")
		}
		if len(items) != 1 {
			return nil, invalidGroupQuery("query parameter must not be repeated: " + key)
		}
		if items[0] == "" || (key == "search" && strings.TrimSpace(items[0]) == "") {
			return nil, invalidGroupQuery("query parameter must not be empty: " + key)
		}
	}
	return values, nil
}

func invalidGroupQuery(message string) error {
	return &errs.Error{Code: errs.InvalidArgument, Message: message}
}

func writeGroupReadJSON(w http.ResponseWriter, requestID, instance string, status int, etag string, payload any) {
	nativehttp.WriteJSON(w, requestID, instance, status, etag, payload)
}

func writeGroupReadProblem(w http.ResponseWriter, requestID, instance string, err error) {
	writeGroupProblem(w, requestID, instance, err, 0, false)
}

func writeGroupCreateProblem(w http.ResponseWriter, requestID, instance string, err error, statusOverride int) {
	writeGroupProblem(w, requestID, instance, err, statusOverride, true)
}

func writeGroupUpdateProblem(w http.ResponseWriter, requestID, instance string, err error, statusOverride int) {
	writeGroupProblem(w, requestID, instance, err, statusOverride, true)
}

func writeGroupProblem(w http.ResponseWriter, requestID, instance string, err error, statusOverride int, invalidAs422 bool) {
	nativehttp.WriteProblem(w, requestID, instance, err, statusOverride, invalidAs422)
}
