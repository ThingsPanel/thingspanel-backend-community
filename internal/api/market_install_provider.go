package api

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"os"

	"project/internal/model"
	"project/internal/repo"
	"project/internal/service"
	"project/pkg/endpoint"
)

// RegisterMarketInstallProviderRoutes is mounted before body/operation logging.
// These purpose-limited machine routes require a dedicated deployment service
// credential. Plan/execution routes also require a currently valid immutable
// installation grant. read-authorize instead checks the current read permission
// of a native-authenticated principal; it neither renews nor issues that grant.
func RegisterMarketInstallProviderRoutes(router *endpoint.Catalog) {
	authenticated := func(c *endpoint.Call) bool {
		configured := os.Getenv("TP_MARKETINSTALL_PROVIDER_TOKEN")
		presented := c.GetHeader("X-TP-Service-Token")
		if os.Getenv("TP_MARKETINSTALL_OWNER") != "encore" || len(configured) < 32 {
			c.AbortWithStatusJSON(503, map[string]any{"errorCode": "INSTALLATION_PROVIDER_DISABLED"})
			return false
		}
		if len(configured) != len(presented) || subtle.ConstantTimeCompare([]byte(configured), []byte(presented)) != 1 {
			c.AbortWithStatusJSON(403, map[string]any{"errorCode": "INSTALLATION_PROVIDER_DENIED"})
			return false
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 10*1024*1024)
		c.Header("Cache-Control", "no-store")
		return true
	}
	failure := func(c *endpoint.Call, err error) {
		status := 503
		code := "INSTALLATION_PROVIDER_UNKNOWN"
		if errors.Is(err, repo.ErrMarketInstallUnauthorized) {
			status = 403
			code = "INSTALLATION_AUTHORIZATION_DENIED"
		}
		c.JSON(status, map[string]any{"errorCode": code})
	}
	router.POST("/internal/market-install/read-authorize", func(c *endpoint.Call) {
		c.Header("Cache-Control", "no-store")
		if !authenticated(c) {
			return
		}
		handleMarketInstallationReadAuthorization(c)
	})
	router.POST("/internal/market-install/prepare", func(c *endpoint.Call) {
		if !authenticated(c) {
			return
		}
		var req model.MarketInstallPrepareRequest
		if err := c.DecodeJSON(&req); err != nil {
			c.JSON(400, map[string]any{"errorCode": "INVALID_INSTALLATION_REQUEST"})
			return
		}
		plan, err := service.ReadMarketInstallPreparedPlan(c.Request.Context(), req)
		if err != nil {
			failure(c, err)
			return
		}
		c.JSON(200, plan)
	})
	router.POST("/internal/market-install/authorize", func(c *endpoint.Call) {
		if !authenticated(c) {
			return
		}
		var req model.MarketInstallStepRequest
		if err := c.DecodeJSON(&req); err != nil {
			c.JSON(400, map[string]any{"errorCode": "INVALID_INSTALLATION_REQUEST"})
			return
		}
		if _, err := service.AuthorizeMarketInstallStep(c.Request.Context(), req); err != nil {
			failure(c, err)
			return
		}
		c.JSON(200, map[string]any{"authorized": true, "tenantId": req.TenantID, "subjectId": req.SubjectID, "payloadHash": req.PayloadHash})
	})
	for _, mode := range []string{"query", "execute"} {
		execute := mode == "execute"
		router.POST("/internal/market-install/"+mode, func(c *endpoint.Call) {
			if !authenticated(c) {
				return
			}
			var req model.MarketInstallStepRequest
			if err := c.DecodeJSON(&req); err != nil {
				c.JSON(400, map[string]any{"errorCode": "INVALID_INSTALLATION_REQUEST"})
				return
			}
			result, err := service.NewMarketInstallProvider().Step(c.Request.Context(), req, execute)
			if err != nil {
				failure(c, err)
				return
			}
			c.JSON(200, result)
		})
	}
}
