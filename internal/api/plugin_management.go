package api

import (
	"github.com/ThingsPanel/thingspanel-common-components/pkg/platformaccess"
	"net/http"
	"project/pkg/endpoint"
	"project/pkg/utils"
)

// RequirePluginManagerSession precedes the existing role and resource checks.
// Device traffic, Agent calls and public catalog consumers do not use it.
func RequirePluginManagerSession(c *endpoint.Call) {
	value, _ := c.Get("claims")
	claims, _ := value.(*utils.UserClaims)
	if !platformaccess.PluginManagerSession(claims.IsDirect(), c.Request.Header) {
		c.Header("Cache-Control", "no-store")
		c.AbortWithStatusJSON(http.StatusForbidden, map[string]any{"code": http.StatusForbidden, "message": "direct user session required"})
		return
	}
	c.Next()
}
