package api

import (
	"net/http"
	"project/internal/dal"
	"project/pkg/endpoint"
)

func (r *NotificationMemberReaderApi) appScope(c *endpoint.Call) (string, bool) {
	if r == nil || !r.enabled {
		readerStatus(c, 404)
		return "", false
	}
	if !r.authenticate(c.Request) {
		readerStatus(c, 401)
		return "", false
	}
	if !r.authorizeDeployment(c.Request) {
		readerStatus(c, 403)
		return "", false
	}
	q := c.Request.URL.Query()
	tenant := q.Get("tenantId")
	if c.Request.Method != "GET" || c.Request.ContentLength != 0 || len(c.Request.TransferEncoding) > 0 || len(q) != 1 || len(q["tenantId"]) != 1 || !validReaderScopeID(tenant) || !validReaderScopeID(c.Param("id")) {
		readerStatus(c, 400)
		return "", false
	}
	c.Header("Cache-Control", "no-store")
	return tenant, true
}

func (r *NotificationMemberReaderApi) GetAppMemberDevices(c *endpoint.Call) {
	tenant, ok := r.appScope(c)
	if !ok {
		return
	}
	rows, err := dal.ReadAppPushDevices(c.Request.Context(), tenant, c.Param("id"), "")
	if err != nil {
		readerStatus(c, 503)
		return
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	c.JSON(http.StatusOK, map[string]any{"tenantId": tenant, "userId": c.Param("id"), "deviceIds": ids})
}
func (r *NotificationMemberReaderApi) GetAppDevice(c *endpoint.Call) {
	tenant, ok := r.appScope(c)
	if !ok {
		return
	}
	rows, err := dal.ReadAppPushDevices(c.Request.Context(), tenant, "", c.Param("id"))
	if err != nil {
		readerStatus(c, 503)
		return
	}
	if len(rows) != 1 {
		readerStatus(c, 404)
		return
	}
	c.JSON(http.StatusOK, rows[0])
}
