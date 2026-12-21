package api

import (
	"errors"
	"github.com/gin-gonic/gin"
	"net/http"
	"project/internal/algorithm"
	"project/pkg/global"
)

func RegisterAlgorithms(v1 *gin.RouterGroup) {
	routes := v1.Group("algorithms")
	routes.GET("", algorithmHandler("catalog"))
	routes.POST("install", algorithmHandler("install"))
	routes.POST("uninstall", algorithmHandler("uninstall"))
	routes.GET("bindings", algorithmHandler("list"))
	routes.POST("bindings", algorithmHandler("save"))
	routes.POST("remove", algorithmHandler("remove"))
	routes.GET("logs", algorithmHandler("logs"))
}

func algorithmHandler(action string) gin.HandlerFunc {
	return func(c *gin.Context) {
		claims, ok := defaultPolicyClaims(c)
		if !ok {
			return
		}
		db := global.DB.WithContext(c.Request.Context())
		tenant := claims.TenantID
		var b algorithm.Binding
		if c.Request.Method == http.MethodPost {
			if err := c.ShouldBindJSON(&b); err != nil {
				writeDefaultPolicyError(c, 400, 100002, "请求参数无效")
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
				writeDefaultPolicyError(c, 400, 100002, err.Error())
			default:
				writeDefaultPolicyError(c, 503, 101001, "算法服务暂不可用")
			}
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, defaultPolicyEnvelope{Code: 200, Message: "Success", Data: data})
	}
}
