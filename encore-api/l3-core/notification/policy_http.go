package notification

import "net/http"

const (
	policyPublicationPath = "/api/v2/notification-policy-publications"
	defaultPolicyPath     = "/api/v2/notification-default-policy"
)

func isPolicyAdmin(p UserPrincipal) bool {
	return containsRole(p.Roles, "TENANT_ADMIN") || containsRole(p.Roles, "SYS_ADMIN")
}

func (h *NotificationHTTPHandler) servePolicy(w http.ResponseWriter, r *http.Request, p UserPrincipal) {
	result, err := h.policyRequest(r, p)
	if err != nil {
		writeNotificationFailure(w, r, err)
		return
	}
	writeManagementSuccess(w, r, http.StatusOK, result)
}

func (h *NotificationHTTPHandler) policyRequest(r *http.Request, p UserPrincipal) (any, error) {
	scope := "notification:read"
	if r.Method != http.MethodGet {
		scope = "notification:manage"
	}
	if err := requireNotificationScope(p, scope); err != nil {
		return nil, err
	}
	if !isPolicyAdmin(p) {
		return nil, coreFailure(403, "admin_required")
	}
	defaults := r.URL.Path == defaultPolicyPath
	ctx, tenant := r.Context(), p.TenantID
	if r.Method == http.MethodGet {
		q := r.URL.Query()
		id := q.Get("nativeGroupId")
		if (defaults && r.URL.RawQuery != "") || (!defaults && (len(q) != 1 || len(q["nativeGroupId"]) != 1 || !validDirectoryPart(id))) {
			return nil, coreFailure(400, "invalid_query")
		}
		db, err := h.Store.database()
		if err != nil {
			return nil, err
		}
		d, status, err := readPolicies(ctx, db, tenant, id, 0)
		if defaults {
			return d, err
		}
		return status, err
	}
	if (defaults && r.Method != http.MethodPut) || (!defaults && r.Method != http.MethodPost) {
		return nil, coreFailure(405, "method_not_allowed")
	}
	key := r.Header.Get("Idempotency-Key")
	if r.URL.RawQuery != "" || len(r.Header.Values("Idempotency-Key")) != 1 || !validIdempotencyKey(key) {
		return nil, coreFailure(400, "invalid_request")
	}
	if defaults {
		var choice defaultChange
		_, digest, err := readManagementBody(r, "NotificationDefaultChange", &choice)
		if err != nil || (choice.ID != "" && !validDirectoryPart(choice.ID)) {
			return nil, coreFailure(400, "invalid_request")
		}
		return h.Store.changePolicy(ctx, tenant, key, digest, publicationChange{}, &choice)
	}
	var change publicationChange
	_, digest, err := readManagementBody(r, "NotificationPublicationChange", &change)
	if err != nil || !validDirectoryPart(change.ID) {
		return nil, coreFailure(400, "invalid_request")
	}
	return h.Store.changePolicy(ctx, tenant, key, digest, change, nil)
}
