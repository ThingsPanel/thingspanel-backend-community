package api

import (
	"errors"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"net/http"
	"project/internal/automationbridge"
	"project/internal/brokercommands"
	"project/internal/service"
	"project/pkg/global"
	"strconv"
)

// RegisterAutomationOwnerRoutes deliberately runs service authentication before
// business processing. It grants no browser session or general community API access.
func RegisterAutomationOwnerRoutes(router *gin.Engine, db *gorm.DB) {
	group := router.Group("/internal/automation", func(c *gin.Context) {
		tenant, err := automationbridge.Authenticate(c.Request)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "invalid automation service identity"})
			return
		}
		c.Set("automation_owner_tenant", tenant)
		c.Next()
	})
	group.POST("/runtime-modbus/disable", func(c *gin.Context) {
		var body struct {
			DeviceID string `json:"deviceId"`
		}
		if c.ShouldBindJSON(&body) != nil || db == nil {
			c.JSON(400, gin.H{"code": 400})
			return
		}
		if e := service.DisableNativeModbus(c.Request.Context(), db, c.GetString("automation_owner_tenant"), body.DeviceID); e != nil {
			c.JSON(409, gin.H{"code": 409})
			return
		}
		_ = service.ClearNativeRuntimeDeviceCache(c.Request.Context(), global.REDIS, body.DeviceID)
		c.JSON(200, gin.H{"code": 200})
	})
	group.POST("/runtime-modbus/project", func(c *gin.Context) {
		var body service.NativeModbusProjection
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
		if c.ShouldBindJSON(&body) != nil || db == nil {
			c.JSON(400, gin.H{"code": 400})
			return
		}
		if err := service.ProjectNativeModbus(c.Request.Context(), db, c.GetString("automation_owner_tenant"), body); err != nil {
			c.JSON(409, gin.H{"code": 409, "message": "projection not confirmed"})
			return
		}
		c.JSON(200, gin.H{"code": 200})
	})
	group.POST("/runtime-devices/register", func(c *gin.Context) {
		var body service.NativeRuntimeRegistration
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 5<<20)
		if c.ShouldBindJSON(&body) != nil {
			c.JSON(400, gin.H{"code": 400})
			return
		}
		if db == nil {
			c.JSON(503, gin.H{"code": 503})
			return
		}
		if c.GetHeader("X-Runtime-Confirm-Only") == "true" {
			at, err := service.ConfirmNativeRuntimeActivation(c.Request.Context(), db, c.GetString("automation_owner_tenant"), automationbridge.Deployment(), body)
			if err != nil {
				c.JSON(409, gin.H{"code": 409})
				return
			}
			c.JSON(200, gin.H{"code": 200, "data": gin.H{"deviceId": body.DeviceID, "eventId": body.EventID, "activationState": "active", "activatedAt": at}})
			return
		}
		err := service.RegisterNativeRuntime(c.Request.Context(), db, c.GetString("automation_owner_tenant"), automationbridge.Deployment(), body)
		if err != nil {
			status := 500
			if errors.Is(err, service.ErrNativeRegistrationInvalid) {
				status = 400
			}
			if errors.Is(err, service.ErrNativeRegistrationConflict) {
				status = 409
			}
			c.JSON(status, gin.H{"code": status, "message": "runtime registration not confirmed"})
			return
		}
		if service.ClearNativeRuntimeDeviceCache(c.Request.Context(), global.REDIS, body.DeviceID) != nil {
			c.JSON(503, gin.H{"code": 503, "message": "runtime cache invalidation not confirmed"})
			return
		}
		if service.RequireNativeCredentialOwnerReady(c.Request.Context()) != nil {
			c.JSON(503, gin.H{"code": 503, "message": "broker credential lease protocol unavailable"})
			return
		}
		if err := service.ConfirmNativeCredentialRevocation(c.Request.Context(), db, body.DeviceID); err != nil {
			c.JSON(503, gin.H{"code": 503, "message": "broker credential revocation not confirmed"})
			return
		}
		result := gin.H{"deviceId": body.DeviceID, "eventId": body.EventID}
		if body.Change != "revocation" {
			at, err := service.ConfirmNativeRuntimeActivation(c.Request.Context(), db, c.GetString("automation_owner_tenant"), automationbridge.Deployment(), body)
			if err != nil {
				c.JSON(409, gin.H{"code": 409})
				return
			}
			result["activationState"] = "active"
			result["activatedAt"] = at
		}
		c.JSON(200, gin.H{"code": 200, "data": result})
	})
	group.POST("/runtime-devices/lifecycle", func(c *gin.Context) {
		var body service.NativeRuntimeLifecycle
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 5<<20)
		if c.ShouldBindJSON(&body) != nil {
			c.JSON(400, gin.H{"code": 400})
			return
		}
		if db == nil || service.RequireNativeCredentialOwnerReady(c.Request.Context()) != nil {
			c.JSON(503, gin.H{"code": 503})
			return
		}
		err := service.ApplyNativeRuntimeLifecycle(c.Request.Context(), db, c.GetString("automation_owner_tenant"), automationbridge.Deployment(), body)
		if err != nil {
			status := 503
			if errors.Is(err, service.ErrNativeRegistrationInvalid) {
				status = 400
			}
			if errors.Is(err, service.ErrNativeRegistrationConflict) {
				status = 409
			}
			c.JSON(status, gin.H{"code": status})
			return
		}
		if service.ClearNativeRuntimeDeviceCache(c.Request.Context(), global.REDIS, body.DeviceID) != nil {
			c.JSON(503, gin.H{"code": 503})
			return
		}
		result := gin.H{"deviceId": body.DeviceID, "eventId": body.EventID, "generation": body.Generation}
		if body.Kind == "template_binding" {
			result["state"] = "applied"
			result["runtimeConfiguration"] = gin.H{"generation": body.RuntimeConfiguration.Generation, "digest": body.RuntimeConfiguration.Digest}
		}
		c.JSON(200, gin.H{"code": 200, "data": result})
	})
	group.GET("/devices", func(c *gin.Context) {
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		size, _ := strconv.Atoi(c.DefaultQuery("page_size", "200"))
		if page < 1 || size < 1 || size > 200 {
			c.JSON(400, gin.H{"code": 400})
			return
		}
		if db == nil {
			c.JSON(503, gin.H{"code": 503})
			return
		}
		tenant := c.GetString("automation_owner_tenant")
		query := db.WithContext(c.Request.Context()).Table("devices AS d").Where("d.tenant_id=? AND d.is_enabled='enabled'", tenant)
		var total int64
		if query.Count(&total).Error != nil {
			c.JSON(500, gin.H{"code": 500})
			return
		}
		var list []struct {
			ID             string `json:"id"`
			TenantID       string `json:"tenant_id"`
			Name           string `json:"name"`
			Label          string `json:"label"`
			DeviceConfigID string `json:"device_config_id"`
			DeviceType     string `json:"device_type"`
			IsOnline       int    `json:"is_online"`
		}
		err := query.Joins("LEFT JOIN device_configs c ON c.id=d.device_config_id AND c.tenant_id=d.tenant_id").Select("d.id,d.tenant_id,coalesce(d.name,'') AS name,coalesce(d.label,'') AS label,coalesce(d.device_config_id,'') AS device_config_id,coalesce(c.device_type,'1') AS device_type,d.is_online").Order("d.id").Offset((page - 1) * size).Limit(size).Scan(&list).Error
		if err != nil {
			c.JSON(500, gin.H{"code": 500})
			return
		}
		c.JSON(200, gin.H{"code": 200, "data": gin.H{"list": list, "total": total}})
	})
	group.POST("/api/v1/:kind/datas/pub", func(c *gin.Context) {
		var body struct {
			DeviceID string `json:"device_id"`
			Value    string `json:"value"`
			Identify string `json:"identify"`
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
		if c.ShouldBindJSON(&body) != nil {
			c.JSON(400, gin.H{"code": 400})
			return
		}
		generation, _ := strconv.ParseInt(c.GetHeader("X-Automation-Generation"), 10, 64)
		id, err := service.SubmitNativeAutomationCommand(c.Request.Context(), service.NativeCommand{TenantID: c.GetString("automation_owner_tenant"), DeploymentID: automationbridge.Deployment(), Kind: c.Param("kind"), DeviceID: body.DeviceID, Identifier: body.Identify, Value: body.Value, Key: c.GetHeader("X-Idempotency-Key"), Scope: c.GetHeader("X-Automation-Scope"), Generation: generation})
		if errors.Is(err, service.ErrNativeSuperseded) {
			c.Header("X-Automation-Superseded", "true")
			c.JSON(409, gin.H{"code": 4090, "message": "generation superseded"})
			return
		}
		if errors.Is(err, brokercommands.ErrConflict) {
			c.JSON(409, gin.H{"code": 4091, "message": "idempotency conflict"})
			return
		}
		if err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, brokercommands.ErrInvalid) || errors.Is(err, brokercommands.ErrRejected) || errors.Is(err, brokercommands.ErrFenced) || errors.Is(err, gorm.ErrRecordNotFound) {
				status = http.StatusBadRequest
			}
			_ = c.Error(err)
			c.JSON(status, gin.H{"code": status, "message": "native command not confirmed"})
			return
		}
		c.JSON(200, gin.H{"code": 200, "data": gin.H{"command_id": id}})
	})
}
