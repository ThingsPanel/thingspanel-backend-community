package api

import (
	"net/http"

	service "project/internal/service"

	"project/pkg/endpoint"
)

type LogoApi struct{}

// UpdateLogo preserves the route but denies custom branding in Community.
// @Router /api/v1/logo [put]
// @Failure 403 {object} map[string]interface{}
func (LogoApi) UpdateLogo(c *endpoint.Call) {
	c.AbortWithStatusJSON(http.StatusForbidden, map[string]any{"code": http.StatusForbidden, "message": "Community branding is read-only"})
}

// GetLogoListByPage 常规设置设置查询
// @Router   /api/v1/logo [get]
func (LogoApi) HandleLogoList(c *endpoint.Call) {
	logoList, err := service.GroupApp.Logo.GetLogoList()
	if err != nil {
		c.Error(err)
		return
	}
	c.Set("data", logoList)
}
