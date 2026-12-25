package middleware

import (
	"net/http"

	"project/pkg/endpoint"
)

// RejectUnboundPluginRuntime closes the legacy anonymous plugin runtime ports
// until their replacement verifies a current managed instance and durable
// business binding. A user's JWT, a service identifier, or an instance ID in a
// request is not that authorization. There is deliberately no environment or
// header switch that turns this guard into an allow path.
//
// This is an explicit unavailable capability, not instance authorization or a
// completed retirement. Keep the underlying owner implementation until the
// managed provider and consumer have passed the common cutover gates.
func RejectUnboundPluginRuntime() endpoint.Handler {
	return func(c *endpoint.Call) {
		c.Header("Cache-Control", "no-store")
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, map[string]any{
			"code":    http.StatusServiceUnavailable,
			"message": "managed plugin instance authorization is not available",
			"data": map[string]any{
				"state":           "blocked",
				"errorCode":       "PLUGIN_RUNTIME_IDENTITY_REQUIRED",
				"automatic_retry": false,
			},
		})
	}
}
