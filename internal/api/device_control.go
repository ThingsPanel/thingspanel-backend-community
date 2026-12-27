package api

import (
	"errors"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"io"
	"net/http"
	cb "project/internal/controlbinding"
	"project/internal/controlstore"
	"project/internal/service"
	"project/pkg/endpoint"
)

func controlError(err error) int {
	switch {
	case errors.Is(err, cb.ErrInvalid):
		return 400
	case errors.Is(err, controlstore.ErrMissing):
		return 404
	case errors.Is(err, controlstore.ErrConflict), errors.Is(err, controlstore.ErrOffline):
		return 409
	default:
		return 503
	}
}

func deviceControlOwner(db *gorm.DB) endpoint.Handler {
	return func(c *endpoint.Call) {
		fail := func(status int) { c.JSON(status, map[string]any{"code": status}) }
		if db == nil {
			fail(503)
			return
		}
		tenant, actor, id := c.GetString("automation_owner_tenant"), c.GetHeader("X-Control-Actor"), c.Param("deviceID")
		if tenant == "" || actor == "" || id == "" {
			fail(403)
			return
		}
		tx := db.WithContext(c.Request.Context())
		var n int64
		if err := tx.Table("users").Where("id=? AND tenant_id=? AND authority='TENANT_ADMIN' AND status='N'", actor, tenant).Count(&n).Error; err != nil {
			fail(503)
			return
		}
		if n != 1 {
			fail(403)
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 32768))
		if err != nil || c.Request.URL.RawQuery != "" {
			fail(400)
			return
		}
		var change *cb.Document
		switch c.Request.Method {
		case http.MethodPost:
			key := c.GetHeader("Idempotency-Key")
			parsed, e := uuid.Parse(key)
			var request cb.Execution
			if e != nil || parsed == uuid.Nil || parsed.String() != key || len(c.Request.Header.Values("Idempotency-Key")) != 1 || cb.Decode(raw, &request) != nil {
				fail(400)
				return
			}
			if err = service.GroupApp.TelemetryData.ExecuteBoundControl(tx, tenant, id, actor, key, request); err != nil {
				fail(controlError(err))
				return
			}
			c.JSON(202, map[string]any{"code": 200, "data": map[string]any{"state": "accepted", "controlId": request.ControlID, "acknowledged": false}})
			return
		case http.MethodPut:
			change = &cb.Document{}
			if cb.Decode(raw, change) != nil {
				fail(400)
				return
			}
		case http.MethodGet:
			if len(raw) != 0 {
				fail(400)
				return
			}
		default:
			fail(405)
			return
		}
		doc, err := controlstore.Configure(tx, tenant, id, change)
		if err != nil {
			fail(controlError(err))
			return
		}
		c.JSON(200, map[string]any{"code": 200, "data": map[string]any{"revision": doc.Revision, "controlBindings": doc.ControlBindings, "canManage": true}})
	}
}
