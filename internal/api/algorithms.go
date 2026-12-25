package api

import (
	"errors"
	"net/http"
	"strings"

	"project/internal/algorithm"
	"project/pkg/global"
	"project/pkg/utils"

	"project/pkg/endpoint"
)

func RegisterAlgorithms(v1 *endpoint.Scope) {
	routes := v1.Group("algorithms")
	routes.GET("", algorithmHandler("catalog"))
	routes.POST("install", algorithmHandler("install"))
	routes.POST("uninstall", algorithmHandler("uninstall"))
	routes.GET("bindings", algorithmHandler("list"))
	routes.POST("bindings", algorithmHandler("save"))
	routes.POST("remove", algorithmHandler("remove"))
	routes.GET("logs", algorithmHandler("logs"))
}

func algorithmError(c *endpoint.Call, status, code int, message string) {
	c.AbortWithStatusJSON(status, map[string]any{"code": code, "message": message})
}

func algorithmTenant(c *endpoint.Call) (string, bool) {
	if strings.TrimSpace(c.GetHeader("x-token")) == "" {
		algorithmError(c, http.StatusUnauthorized, 200001, "authenticated user session required")
		return "", false
	}
	value, _ := c.Get("claims")
	claims, _ := value.(*utils.UserClaims)
	if claims == nil || strings.TrimSpace(claims.ID) == "" || strings.TrimSpace(claims.TenantID) == "" {
		algorithmError(c, http.StatusUnauthorized, 200001, "authenticated tenant session required")
		return "", false
	}
	switch strings.ToUpper(strings.TrimSpace(claims.Authority)) {
	case "TENANT_ADMIN", "SYS_ADMIN":
		return strings.TrimSpace(claims.TenantID), true
	default:
		algorithmError(c, http.StatusForbidden, 201001, "tenant administrator required")
		return "", false
	}
}

func algorithmHandler(action string) endpoint.Handler {
	return func(c *endpoint.Call) {
		tenant, ok := algorithmTenant(c)
		if !ok {
			return
		}
		db := global.DB.WithContext(c.Request.Context())
		var b algorithm.Binding
		if c.Request.Method == http.MethodPost {
			if err := c.DecodeJSON(&b); err != nil {
				algorithmError(c, http.StatusBadRequest, 100002, "请求参数无效")
				return
			}
		}
		b.TenantID = tenant
		var data any = true
		var err error
		switch action {
		case "catalog":
			data, err = algorithm.CatalogFor(db, tenant)
		case "install", "uninstall":
			err = algorithm.Install(db, tenant, b.AlgorithmID, action == "uninstall")
		case "list":
			data, err = algorithm.List(db, tenant, c.Query("scope"), c.Query("scope_id"))
		case "save", "remove":
			err = algorithm.Save(db, b, action == "remove")
		case "logs":
			data, err = algorithm.Logs(db, tenant, c.Query("device_id"))
		}
		if err != nil {
			switch {
			case errors.Is(err, algorithm.ErrBinding), errors.Is(err, algorithm.ErrScope), errors.Is(err, algorithm.ErrMissing), errors.Is(err, algorithm.ErrConflict), errors.Is(err, algorithm.ErrInUse):
				algorithmError(c, http.StatusBadRequest, 100002, err.Error())
			default:
				algorithmError(c, http.StatusServiceUnavailable, 101001, "算法服务暂不可用")
			}
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, map[string]any{"code": 200, "message": "Success", "data": data})
	}
}
