package devicemetadata

import (
	"encoding/hex"
	"net/http"
	"strings"

	"encore.app/internal/authz"
	"encore.app/l1-access/authn"

	"encore.dev/beta/errs"
	dg "github.com/ThingsPanel/thingspanel-common-components/pkg/devicegroup"
	v2 "github.com/ThingsPanel/thingspanel-common-components/pkg/devicegroup/v2"
)

type groupWritePrincipal struct {
	tenantID  string
	subjectID string
	actorID   string
}

func groupPrincipalForWrite() (groupWritePrincipal, error) {
	data := authn.CurrentData()
	if data == nil {
		return groupWritePrincipal{}, &errs.Error{Code: errs.Unauthenticated, Message: "missing authenticated principal"}
	}
	tenantID, err := requiredTenantID(data)
	if err != nil {
		return groupWritePrincipal{}, err
	}
	subjectID := strings.TrimSpace(data.UserID)
	if subjectID == "" || len(subjectID) > 128 {
		return groupWritePrincipal{}, &errs.Error{Code: errs.Unauthenticated, Message: "missing authenticated subject"}
	}
	if !authz.Can(data, "group", "write") {
		return groupWritePrincipal{}, &errs.Error{Code: errs.PermissionDenied, Message: "role is not authorized to write device groups"}
	}
	return groupWritePrincipal{
		tenantID: normalizePrincipalID(tenantID), subjectID: subjectID, actorID: subjectID,
	}, nil
}

func validIdempotencyKey(key string) bool {
	if len(key) < 8 || len(key) > 128 {
		return false
	}
	for _, r := range key {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("._:-", r)) {
			return false
		}
	}
	return true
}

func idempotencyConflict(message string) error {
	return &errs.Error{Code: errs.AlreadyExists, Message: message}
}
func validDeviceGroupIfMatch(value string) bool {
	if len(value) != len(`"sha256-`)+64+1 || !strings.HasPrefix(value, `"sha256-`) || !strings.HasSuffix(value, `"`) {
		return false
	}
	_, err := hex.DecodeString(value[len(`"sha256-`) : len(value)-1])
	return err == nil
}

func serveGroupWrite(w http.ResponseWriter, r *http.Request) {
	id := newID()
	actor, err := groupPrincipalForWrite()
	if err != nil {
		writeGroupUpdateProblem(w, id, r.URL.Path, err, 0)
		return
	}
	service, who, err := currentGroups(actor.tenantID)
	if err != nil {
		writeGroupUpdateProblem(w, id, r.URL.Path, err, 0)
		return
	}
	v2.New(service, func(*http.Request) (dg.Principal, string, error) { return who, id, nil }).ServeHTTP(w, r)
}

//encore:api auth raw method=POST path=/api/v2/device-groups
func (s *Service) CreateDeviceGroup(w http.ResponseWriter, r *http.Request) {
	serveGroupWrite(w, r)
}

//encore:api auth raw method=PATCH path=/api/v2/device-groups/:groupID
func (s *Service) UpdateDeviceGroup(w http.ResponseWriter, r *http.Request) {
	serveGroupWrite(w, r)
}

//encore:api auth raw method=POST path=/api/v2/device-groups/:groupID/moves
func (s *Service) MoveDeviceGroup(w http.ResponseWriter, r *http.Request) {
	serveGroupWrite(w, r)
}

//encore:api auth raw method=DELETE path=/api/v2/device-groups/:groupID
func (s *Service) DeleteDeviceGroup(w http.ResponseWriter, r *http.Request) {
	serveGroupWrite(w, r)
}

//encore:api auth raw method=POST path=/api/v2/device-groups/:groupID/member-additions
func (s *Service) AddDeviceGroupMembers(w http.ResponseWriter, r *http.Request) {
	serveGroupWrite(w, r)
}

//encore:api auth raw method=POST path=/api/v2/device-groups/:groupID/member-removals
func (s *Service) RemoveDeviceGroupMembers(w http.ResponseWriter, r *http.Request) {
	serveGroupWrite(w, r)
}
