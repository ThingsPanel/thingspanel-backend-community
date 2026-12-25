package api

import (
	"context"
	"net/http"
	"time"

	"project/internal/health"
	"project/pkg/global"
	"project/pkg/utils"

	"project/pkg/endpoint"
)

type SystemApi struct{}

// /api/v1/systime
func (*SystemApi) HandleSystime(c *endpoint.Call) {
	c.Set("data", map[string]interface{}{"systime": utils.GetSecondTimestamp()})
}

// HealthProbes builds the readiness probes from the process globals. The
// schema ledger (sys_version) exists only on PostgreSQL, so it is checked there.
func HealthProbes() []health.Probe {
	probes := []health.Probe{
		{Name: "database", Run: func(ctx context.Context) (bool, string) {
			if global.DB == nil {
				return false, health.ReasonNotConfigured
			}
			sqlDB, err := global.DB.DB()
			if err != nil || sqlDB.PingContext(ctx) != nil {
				return false, health.ReasonUnreachable
			}
			return true, ""
		}},
		{Name: "redis", Run: func(ctx context.Context) (bool, string) {
			if global.REDIS == nil {
				return false, health.ReasonNotConfigured
			}
			if global.REDIS.Ping(ctx).Err() != nil {
				return false, health.ReasonUnreachable
			}
			return true, ""
		}},
	}
	if global.DB != nil && global.DB.Dialector != nil && global.DB.Dialector.Name() == "postgres" {
		probes = append(probes, health.SchemaProbe(func(ctx context.Context) (int, error) {
			var n int
			err := global.DB.WithContext(ctx).Raw("SELECT version_number FROM sys_version ORDER BY version_number DESC LIMIT 1").Scan(&n).Error
			return n, err
		}, global.VERSION_NUMBER))
	}
	return probes
}

// 健康检查 /health
func (*SystemApi) HealthCheck(c *endpoint.Call) {
	c.Set("data", nil)
}

// 获取系统版本 /api/v1/sys_version
func (*SystemApi) HandleSysVersion(c *endpoint.Call) {
	c.Set("data", map[string]interface{}{"version": global.SYSTEM_VERSION})
}

// SystemHealthStatus only exposes the last sanitized sample to a direct platform administrator.
func SystemHealthStatus(c *endpoint.Call) {
	c.Header("Cache-Control", "no-store")
	v, _ := c.Get("claims")
	claims, _ := v.(*utils.UserClaims)
	if claims == nil || claims.Authority != "SYS_ADMIN" || claims.Delegated {
		c.AbortWithStatusJSON(http.StatusForbidden, map[string]any{"code": 403, "message": "Forbidden"})
		return
	}
	c.Set("data", health.Current(time.Now()))
}
